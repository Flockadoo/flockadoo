package update

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/setup"
	"github.com/Flockadoo/flockadoo/pkg/version"
)

const githubRepo = "flockadoo/flockadoo"

// Release is the newest client the server is advertising.
type Release struct {
	Latest      string
	Min         string
	DownloadURL string
}

// FetchRelease reads the client release from the server. The server mirrors GitHub.
func FetchRelease(ctx context.Context, platformURL string) (Release, error) {
	if platformURL == "" {
		return Release{}, fmt.Errorf("platform URL is not set")
	}
	rel, err := fetchFromNode(ctx, platformURL)
	if err != nil {
		return Release{}, err
	}
	if rel.Latest == "" {
		return Release{}, fmt.Errorf("node has not published a client version yet")
	}
	// The version becomes part of the download address, where "..", a query
	// or a fragment would name something else.
	if !releaseVersion.MatchString(rel.Latest) {
		return Release{}, fmt.Errorf("node published %q, which is not a release version", rel.Latest)
	}
	return rel, nil
}

var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

// Remember stores the server's release so the running console and tray can show it.
func Remember(rel Release) {
	if nodeapi.Newer(rel.Min, version.Version) {
		nodeapi.NoteRequired(rel.Min, rel.Latest, rel.DownloadURL)
		return
	}
	nodeapi.NoteLatest(rel.Latest)
}

// Notice is the line printed at startup. required means the server will reject this build.
func Notice(rel Release) (message string, required bool) {
	cur := version.Version
	if nodeapi.Newer(rel.Min, cur) {
		return fmt.Sprintf("Update required: %s -> %s. Run 'flockadoo update' then restart.", cur, rel.Latest), true
	}
	if nodeapi.Newer(rel.Latest, cur) {
		return fmt.Sprintf("Update available: %s -> %s. Run 'flockadoo update' then restart.", cur, rel.Latest), false
	}
	return "", false
}

// Apply downloads the newest build, checks checksums.txt, and replaces this
// binary. configPath is the config the client runs from ("" for the default).
// The caller must not be the running daemon. Progress goes to out.
func Apply(ctx context.Context, platformURL, configPath string, checkOnly bool, out io.Writer) error {
	if config.InDocker() {
		_, _ = fmt.Fprintln(out, "This client is running in Docker. Pull the latest image and restart the container.")
		return nil
	}
	var rel Release
	err := setup.SpinWhile(out, "Checking for updates", func() error {
		cctx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		var ferr error
		rel, ferr = FetchRelease(cctx, platformURL)
		if errors.Is(ferr, context.DeadlineExceeded) {
			return fmt.Errorf("%s did not answer within %s; try again later", platformURL, checkTimeout)
		}
		return ferr
	})
	if err != nil {
		return err
	}
	// An update only goes forward: a minimum above the published release must
	// not install that release over a newer client.
	if !nodeapi.Newer(rel.Latest, version.Version) {
		if nodeapi.Newer(rel.Min, version.Version) {
			return fmt.Errorf("the server requires flockadoo %s, but its latest release %s is not newer than this %s", rel.Min, rel.Latest, version.Version)
		}
		_, _ = fmt.Fprintf(out, "flockadoo %s is up to date.\n", version.Version)
		return nil
	}
	msg, _ := Notice(rel)
	_, _ = fmt.Fprintln(out, msg)
	if checkOnly {
		return nil
	}
	if running, err := daemonRunning(ctx, configPath); err != nil {
		return err
	} else if running {
		return fmt.Errorf("flockadoo is running. Stop it, then run 'flockadoo update' again")
	}
	asset := assetName()
	zipURL := assetURL(rel, asset)
	dir, err := os.MkdirTemp("", "flockadoo-update-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	zipPath := filepath.Join(dir, asset)
	if err := setup.SpinWhile(out, "Downloading "+asset, func() error {
		return download(ctx, zipURL, zipPath)
	}); err != nil {
		return err
	}
	if err := setup.SpinWhile(out, "Verifying checksum", func() error {
		return verifyChecksum(ctx, rel, asset, zipPath)
	}); err != nil {
		return err
	}
	binPath, err := unzipBinary(zipPath, dir)
	if err != nil {
		return err
	}
	if err := replaceExecutable(binPath); err != nil {
		return installError(err)
	}
	_, _ = fmt.Fprintf(out, "Updated to %s. Restart flockadoo.\n", rel.Latest)
	return nil
}

// RemoveStaleBackup deletes the previous Windows executable left beside the new one.
func RemoveStaleBackup() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exe + ".old")
}

func fetchFromNode(ctx context.Context, platformURL string) (Release, error) {
	url := strings.TrimRight(platformURL, "/") + "/api/client/version"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	resp, err := nodeapi.NewHTTPClient(0).Do(req)
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GET /api/client/version returned %d", resp.StatusCode)
	}
	var body struct {
		Latest      string `json:"latest"`
		Min         string `json:"min_supported"`
		DownloadURL string `json:"download_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Release{}, err
	}
	return Release{Latest: body.Latest, Min: body.Min, DownloadURL: body.DownloadURL}, nil
}

func assetName() string {
	return fmt.Sprintf("flockadoo-%s-%s.zip", runtime.GOOS, runtime.GOARCH) //nolint:forbidigo // the release asset for the platform this binary runs on (PLAT-2, item H1)
}

// assetURL is the release's file on GitHub. The server names the version, not
// the address: the binary and its checksums would both come from there.
func assetURL(rel Release, asset string) string {
	tag := rel.Latest
	if tag != "" && !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	if tag == "" {
		return "https://github.com/" + githubRepo + "/releases/latest/download/" + asset
	}
	return "https://github.com/" + githubRepo + "/releases/download/" + tag + "/" + asset
}

func checksumURL(rel Release) string {
	asset := assetURL(rel, "checksums.txt")
	return asset[:strings.LastIndex(asset, "/")+1] + "checksums.txt"
}

// downloadClient bounds a release download; the binary is tens of megabytes.
var downloadClient = &http.Client{Timeout: 10 * time.Minute}

func download(ctx context.Context, url, dest string) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s returned %d", url, resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	// A failed Close can lose written data, so it is an error too.
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(f, resp.Body)
	return err
}

func verifyChecksum(ctx context.Context, rel Release, asset, zipPath string) error {
	sumsPath := zipPath + ".sums"
	if err := download(ctx, checksumURL(rel), sumsPath); err != nil {
		return fmt.Errorf("download checksums: %w", err)
	}
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	var expected string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == asset {
			expected = strings.ToLower(fields[0])
		}
	}
	if expected == "" {
		return fmt.Errorf("checksums.txt has no entry for %s", asset)
	}
	f, err := os.Open(zipPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("checksum mismatch for %s", asset)
	}
	return nil
}

func unzipBinary(zipPath, dir string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	// The release zips are named for the one binary in them.
	want := strings.TrimSuffix(filepath.Base(zipPath), ".zip")
	for _, f := range r.File {
		if name := path.Base(f.Name); f.FileInfo().IsDir() || (name != want && name != want+".exe") {
			continue
		}
		src, err := f.Open()
		if err != nil {
			return "", err
		}
		dest := filepath.Join(dir, "flockadoo.new")
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = src.Close()
			return "", err
		}
		_, copyErr := io.Copy(out, src) //nolint:gosec // G110: the archive matched the release's checksums.txt before it is opened; whoever could publish a bomb could publish any binary
		_ = src.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return dest, nil
	}
	return "", fmt.Errorf("zip did not contain %s", want)
}

// checkTimeout bounds asking the server for the newest release.
var checkTimeout = 30 * time.Second

// installError says what to do when the new binary cannot be put in place.
func installError(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w. The folder flockadoo is installed in needs root; run: sudo flockadoo update", err)
	}
	return err
}

func replaceExecutable(newPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if err := os.Chmod(newPath, 0o755); err != nil {
		return err
	}
	// The download lives under MkdirTemp. That is often a different filesystem
	// from the installed binary, and rename returns EXDEV.
	staged := exe + ".new"
	_ = os.Remove(staged)
	if err := moveFile(newPath, staged); err != nil {
		return fmt.Errorf("install new binary: %w", err)
	}
	if runtime.GOOS == "windows" { //nolint:forbidigo // Windows cannot replace a running executable (PLAT-2, item H1)
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("rename current binary: %w", err)
		}
		if err := os.Rename(staged, exe); err != nil {
			_ = os.Rename(old, exe)
			_ = os.Remove(staged)
			return fmt.Errorf("install new binary: %w", err)
		}
		return nil
	}
	if err := os.Rename(staged, exe); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("install new binary: %w", err)
	}
	return nil
}

// renameFile is os.Rename. Tests swap it to force the copy fallback.
var renameFile = os.Rename

// moveFile renames src onto dst, or copies when they are on different filesystems.
func moveFile(src, dst string) error {
	if err := renameFile(src, dst); err == nil {
		return nil
	} else if copyErr := copyRegularFile(src, dst); copyErr != nil {
		return err
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = os.Remove(src)
	return nil
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return nil
}

func daemonRunning(ctx context.Context, configPath string) (bool, error) {
	if configPath == "" {
		var err error
		if configPath, err = config.DefaultPath(); err != nil {
			return false, nil //nolint:nilerr // no config path: no daemon to look for
		}
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return false, nil //nolint:nilerr // no daemon starts from a config that does not load
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/status", cfg.Server.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false, nil //nolint:nilerr // nothing answering on the status port means not running
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}
