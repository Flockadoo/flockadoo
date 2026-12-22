package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	dl "github.com/Flockadoo/flockadoo/internal/download"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
)

// llamacpp.json pins the ggml-org/llama.cpp release the client installs on
// Windows, macOS and Linux: its tag and the SHA-256 of each archive, from GitHub's
// published asset digests (model revisions plan, item L1). The tag moves
// only when the serve flags or the cache file names change; llama.cpp
// releases several times a day. Moving it is a pull request; nothing at run
// time changes it.
//
//go:embed llamacpp.json
var llamaJSON []byte

// llamaReleases is where ggml-org publishes llama.cpp's release archives.
const llamaReleases = "https://github.com/ggml-org/llama.cpp/releases/download"

// llamaPin is the pinned llama.cpp release.
type llamaPin struct {
	Tag    string            `json:"tag"`
	SHA256 map[string]string `json:"sha256"`
}

func loadLlamaPin() (llamaPin, error) {
	var p llamaPin
	if err := json.Unmarshal(llamaJSON, &p); err != nil {
		return llamaPin{}, fmt.Errorf("llamacpp.json: %w", err)
	}
	return p, nil
}

// llamaSource is where the pinned llama.cpp comes from: the release site, the
// pin, the platform and the HTTP client. The zero value is the real one.
type llamaSource struct {
	BaseURL string
	Pin     llamaPin
	GOOS    string
	GOARCH  string
	Client  *http.Client
}

func (s llamaSource) withDefaults() (llamaSource, error) {
	if s.BaseURL == "" {
		s.BaseURL = llamaReleases
	}
	if s.Pin.Tag == "" {
		p, err := loadLlamaPin()
		if err != nil {
			return s, err
		}
		s.Pin = p
	}
	if s.GOOS == "" {
		s.GOOS, s.GOARCH = runtime.GOOS, runtime.GOARCH //nolint:forbidigo // the one read of the host platform here; llamaArchives is a pure function of it (PLAT-2)
	}
	if s.Client == nil {
		s.Client = downloadClient
	}
	return s, nil
}

// llamaArchives names the release archives installed on a platform, in order.
func llamaArchives(goos, goarch, tag string) ([]string, error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return []string{"llama-" + tag + "-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip"}, nil
	case "darwin/arm64":
		return []string{"llama-" + tag + "-bin-macos-arm64.tar.gz"}, nil
	case "darwin/amd64":
		return nil, fmt.Errorf("llama.cpp auto-install on macOS requires Apple Silicon")
	case "linux/amd64":
		return linuxLlamaArchives(tag, "cuda-12.8-x64"), nil // CUDA 12 runs on older drivers than 13
	case "linux/arm64":
		return linuxLlamaArchives(tag, "cuda-13.5-arm64"), nil // the one CUDA build for arm64
	}
	return nil, fmt.Errorf("llama.cpp auto-install is not supported on %s/%s", goos, goarch)
}

func linuxLlamaArchives(tag, build string) []string {
	name := "llama-" + tag + "-bin-ubuntu-" + build + ".tar.gz"
	return []string{name, "cudart-" + name}
}

// llamaMinGlibc is the glibc the pinned Linux archives are linked against
// (objdump -T on b13501). Check it when the tag moves.
const llamaMinGlibc = "2.38"

// checkGlibc refuses a Linux too old to run the pinned archives, given the
// output of getconf GNU_LIBC_VERSION. An output it cannot read is not refused.
func checkGlibc(getconf string) error {
	have := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(getconf), "glibc"))
	if !nodeapi.Newer(llamaMinGlibc, have) {
		return nil
	}
	return fmt.Errorf("the llama.cpp build needs glibc %s or newer (Ubuntu 24.04 has it) and this machine has %s. Build llama.cpp %s or newer yourself with -DGGML_CUDA=ON, put llama-server on the PATH and run flockadoo setup again",
		llamaMinGlibc, have, minRelease(KindLlamaCpp))
}

// installLlamaWith downloads every archive for the platform, checks each
// against its pinned SHA-256, and only then unpacks them into dir. An archive
// without a pin is never downloaded; one that does not match installs nothing.
func installLlamaWith(ctx context.Context, w io.Writer, dir string, src llamaSource) error {
	src, err := src.withDefaults()
	if err != nil {
		return err
	}
	names, err := llamaArchives(src.GOOS, src.GOARCH, src.Pin.Tag)
	if err != nil {
		return err
	}
	for _, name := range names {
		if src.Pin.SHA256[name] == "" {
			return fmt.Errorf("this client pins no checksum for %s; update the client", name)
		}
	}
	tmp, err := os.MkdirTemp("", "llama-cpp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	_, _ = fmt.Fprintf(w, "Installing llama.cpp %s into %s...\n", src.Pin.Tag, dir)
	files := make([]string, 0, len(names))
	for _, name := range names {
		url := src.BaseURL + "/" + src.Pin.Tag + "/" + name
		_, _ = fmt.Fprintf(w, "Downloading %s\n", url)
		f, err := dl.Verified(ctx, src.Client, url, src.Pin.SHA256[name], tmp)
		if err != nil {
			return fmt.Errorf("install llama.cpp: %w", err)
		}
		files = append(files, f)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Unpacked beside the install and moved in whole: a failure half way leaves
	// no engine without its libraries, and a running one keeps its own files.
	staged := filepath.Join(dir, ".new")
	if err := os.RemoveAll(staged); err != nil { // left by an install that was killed
		return err
	}
	if err := os.Mkdir(staged, 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staged) }()
	for i, f := range files {
		extract := extractZip
		if strings.HasSuffix(names[i], ".tar.gz") {
			extract = extractTarGz
		}
		if err := extract(f, staged); err != nil {
			return fmt.Errorf("unpacking %s: %w", names[i], err)
		}
	}
	entries, err := os.ReadDir(staged)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(staged, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			return fmt.Errorf("installing llama.cpp (stop it if it is running): %w", err)
		}
	}
	return nil
}
