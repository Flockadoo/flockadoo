package engine

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func installLlamaCpp(ctx context.Context, w io.Writer) error {
	dir, err := llamaInstallDir()
	if err != nil {
		return err
	}
	if runtime.GOOS == "linux" { //nolint:forbidigo // platform branch in shared code (PLAT-2, item H1)
		out, _ := exec.CommandContext(ctx, "getconf", "GNU_LIBC_VERSION").Output() // no getconf: unknown, not refused
		if err := checkGlibc(string(out)); err != nil {
			return err
		}
	}
	return installLlamaWith(ctx, w, dir, llamaSource{})
}

func llamaInstallDir() (string, error) {
	if runtime.GOOS == "windows" { //nolint:forbidigo // platform branch in shared code (PLAT-2, item H1)
		base := os.Getenv("LOCALAPPDATA") //nolint:forbidigo // Windows' per-user program folder (PLAT-2, item H1 moves it to a build-tagged file)
		if base == "" {
			return "", fmt.Errorf("LOCALAPPDATA is unset")
		}
		return filepath.Join(base, "flockadoo", "llama.cpp"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "flockadoo", "llama.cpp"), nil
}

func extractZip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if err := writeArchiveFile(dest, filepath.Base(f.Name), f.Mode(), func() (io.ReadCloser, error) {
			return f.Open()
		}); err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.FileInfo().IsDir() {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink {
			if err := writeArchiveLink(dest, filepath.Base(hdr.Name), hdr.Linkname); err != nil {
				return err
			}
			continue
		}
		name := filepath.Base(hdr.Name)
		mode := hdr.FileInfo().Mode()
		if err := writeArchiveFile(dest, name, mode, func() (io.ReadCloser, error) {
			return io.NopCloser(tr), nil
		}); err != nil {
			return err
		}
	}
}

// writeArchiveLink makes name in dest a symlink to target, as the archive has
// it: the macOS release links libllama.0.dylib to libllama.0.7.0.dylib, and
// llama-server loads the link. Only a link to a file beside it is made.
func writeArchiveLink(dest, name, target string) error {
	if name == "" || name == "." || strings.Contains(name, "..") {
		return nil
	}
	if target == "" || target == "." || target == ".." || filepath.IsAbs(target) || strings.ContainsAny(target, `/\`) {
		return fmt.Errorf("the archive links %s to %q, outside the install folder", name, target)
	}
	link := filepath.Join(dest, name)
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(target, link)
}

func writeArchiveFile(dest, name string, mode os.FileMode, open func() (io.ReadCloser, error)) (err error) {
	if name == "" || name == "." || strings.Contains(name, "..") {
		return nil
	}
	rc, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	outPath := filepath.Join(dest, name)
	// A new file, never a write into the old one: a running llama-server has it mapped.
	if err := os.Remove(outPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, modeOrExec(mode))
	if err != nil {
		return err
	}
	// A failed Close can lose written data, so it is an error too.
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, rc)
	return err
}

func modeOrExec(mode os.FileMode) os.FileMode {
	if runtime.GOOS == "windows" { //nolint:forbidigo // platform branch in shared code (PLAT-2, item H1)
		return 0o644
	}
	if mode&0o111 != 0 {
		return mode
	}
	return 0o755
}
