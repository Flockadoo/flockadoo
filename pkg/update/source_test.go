package update

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The server says which version is newest, never where to get it: the binary
// and its checksums would both come from whoever set that address.
func TestTheDownloadAddressIsNotTakenFromTheServer(t *testing.T) {
	rel := Release{Latest: "1.4.0", DownloadURL: "https://example.test/dl"}
	for _, got := range []string{assetURL(rel, "flockadoo-linux-amd64.zip"), checksumURL(rel)} {
		if !strings.HasPrefix(got, "https://github.com/"+githubRepo+"/releases/download/v1.4.0/") {
			t.Errorf("download from %s", got)
		}
	}
}

// min_supported can force the download while latest is not a semver. GitHub
// resolves ".." and "%2e%2e" in /releases/download, so that string would be
// the address of the zip and of checksums.txt. A real tag still resolves.
func TestAClientVersionCannotNameAnotherRepository(t *testing.T) {
	bad := []string{
		"v/../../../../../attacker/pwn/releases/download/v1.0.0",
		"v/%2e%2e/%2e%2e/%2e%2e/%2e%2e/%2e%2e/attacker/pwn/releases/download/v1.0.0",
		`1.4.0\..\..\attacker\pwn`,
		"1.4.0?x=https://attacker.example/a.zip",
		"https://attacker.example/releases/download/v1.0.0",
		"1.4.0/flockadoo-linux-amd64.zip",
		"v1.4.0#/../../attacker",
	}
	for _, latest := range bad {
		rel := Release{Latest: latest, Min: "99.0.0", DownloadURL: "https://example.test/dl"}
		if got := assetURL(rel, "flockadoo-linux-amd64.zip"); got != "" {
			t.Errorf("binary URL for %q = %s", latest, got)
		}
		if got := checksumURL(rel); got != "" {
			t.Errorf("checksum URL for %q = %s", latest, got)
		}
	}
	for _, latest := range []string{"1.4.0", "v0.49.3", "1.2.0-test", "v1.2.0-rc.1"} {
		rel := Release{Latest: latest, DownloadURL: "https://example.test/dl"}
		got := assetURL(rel, "flockadoo-linux-amd64.zip")
		prefix := "https://github.com/" + githubRepo + "/releases/download/"
		rest := strings.TrimPrefix(got, prefix)
		tag, file, ok := strings.Cut(rest, "/")
		if !ok || file != "flockadoo-linux-amd64.zip" || strings.Contains(tag, "/") || !strings.HasPrefix(tag, "v") {
			t.Errorf("latest %q -> %s", latest, got)
		}
		if sums := checksumURL(rel); sums != prefix+tag+"/checksums.txt" {
			t.Errorf("latest %q checksums %s", latest, sums)
		}
	}
}

func zipWith(t *testing.T, asset string, names ...string) (zipPath, dir string) {
	t.Helper()
	dir = t.TempDir()
	zipPath = filepath.Join(dir, asset)
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for _, n := range names {
		e, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = e.Write([]byte(n))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath, dir
}

// Only the release's own binary is installed, wherever it sits in the zip.
func TestOnlyTheExpectedBinaryIsUnzipped(t *testing.T) {
	for asset, name := range map[string]string{
		"flockadoo-linux-amd64.zip":   "flockadoo-linux-amd64",
		"flockadoo-windows-amd64.zip": "flockadoo-windows-amd64.exe",
	} {
		zipPath, dir := zipWith(t, asset, "README", name)
		got, err := unzipBinary(zipPath, dir)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(got); string(raw) != name {
			t.Errorf("%s: unzipped %q, want %s", asset, raw, name)
		}
	}
	zipPath, dir := zipWith(t, "flockadoo-linux-amd64.zip", "something-else")
	if _, err := unzipBinary(zipPath, dir); err == nil {
		t.Error("a zip without the release's binary was accepted")
	}
}
