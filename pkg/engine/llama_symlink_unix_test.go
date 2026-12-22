//go:build !windows

package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// The macOS llama.cpp archive links its libraries by symlink:
// libllama.0.dylib -> libllama.0.7.0.dylib, libggml.dylib -> libggml.0.dylib.
// llama-server loads @rpath/libllama.0.dylib. The unpacker wrote each symlink
// as an empty file, so the installed llama-server could not load its
// libraries (found in L1's real run of b11770, 2026-11-24). A link is now
// unpacked as a link, and only to a file beside it: one pointing elsewhere is
// refused. The Windows archives are zips of plain files; symlinks there need
// privileges, so this test runs on Unix only.

type tarEntry struct {
	name, body, link string
}

func tarGzFile(t *testing.T, entries ...tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			hdr = &tar.Header{Name: e.name, Mode: 0o755, Typeflag: tar.TypeSymlink, Linkname: e.link}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.body != "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "llama.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestALibrarySymlinkInTheArchiveIsUnpackedAsALink(t *testing.T) {
	archive := tarGzFile(t,
		tarEntry{name: "llama-b1/libllama.0.7.0.dylib", body: "the library"},
		tarEntry{name: "llama-b1/libllama.0.dylib", link: "libllama.0.7.0.dylib"},
		tarEntry{name: "llama-b1/libllama.dylib", link: "libllama.0.dylib"},
	)
	dir := t.TempDir()
	if err := extractTarGz(archive, dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libllama.0.dylib", "libllama.dylib"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != "the library" {
			t.Errorf("%s reads %q, %v; want the library it links to", name, got, err)
		}
	}
}

// A link that points outside the install folder is not created.
func TestASymlinkOutOfTheInstallFolderIsRefused(t *testing.T) {
	for _, target := range []string{"../../etc/passwd", "/etc/passwd", "sub/../../x"} {
		archive := tarGzFile(t, tarEntry{name: "llama-b1/evil.dylib", link: target})
		dir := t.TempDir()
		_ = extractTarGz(archive, dir)
		if _, err := os.Lstat(filepath.Join(dir, "evil.dylib")); err == nil {
			if dest, _ := os.Readlink(filepath.Join(dir, "evil.dylib")); dest != "" {
				t.Errorf("link to %q was created as %q", target, dest)
			}
		}
	}
}

// The Linux install: both archives, each in its own folder, land in one
// folder with the library links kept.
func TestLlamaCppIsInstalledOnLinux(t *testing.T) {
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const llama, cudart = "llama-b1-bin-ubuntu-cuda-12.8-x64.tar.gz", "cudart-llama-b1-bin-ubuntu-cuda-12.8-x64.tar.gz"
	archives := map[string][]byte{
		llama: read(tarGzFile(t,
			tarEntry{name: "llama-b1/llama-server", body: "server"},
			tarEntry{name: "llama-b1/libllama.so.1", link: "libllama.so.1.2.0"},
			tarEntry{name: "llama-b1/libllama.so.1.2.0", body: "lib"})),
		cudart: read(tarGzFile(t, tarEntry{name: "cudart/libcudart.so.12", body: "cudart"})),
	}
	srv, _ := llamaRelease(t, "b1", archives)
	dir := t.TempDir()
	src := llamaSource{BaseURL: srv.URL, GOOS: "linux", GOARCH: "amd64", Client: srv.Client(),
		Pin: llamaPin{Tag: "b1", SHA256: map[string]string{llama: sha256Hex(archives[llama]), cudart: sha256Hex(archives[cudart])}}}
	if err := installLlamaWith(t.Context(), io.Discard, dir, src); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"llama-server": "server", "libllama.so.1": "lib", "libcudart.so.12": "cudart"} {
		if got := string(read(filepath.Join(dir, name))); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// A reinstall replaces the files and never writes into them: a running
// llama-server still has the old ones mapped.
func TestAReinstallDoesNotWriteIntoTheRunningEnginesFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "libllama.so"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	running, err := os.Open(filepath.Join(dir, "libllama.so"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = running.Close() }()
	if err := extractTarGz(tarGzFile(t, tarEntry{name: "libllama.so", body: "new"}), dir); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(running); err != nil || string(got) != "old" {
		t.Errorf("the running engine's file now reads %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "libllama.so")); err != nil || string(got) != "new" {
		t.Errorf("the installed file is %q, %v", got, err)
	}
}
