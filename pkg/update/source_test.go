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
