package engine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func metalWorld(t *testing.T, handler http.HandlerFunc) (venv string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the vLLM Metal installer is a bash script") //nolint:forbidigo // platform-specific: bash
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := vllmMetalInstallURL
	vllmMetalInstallURL = srv.URL + "/install.sh"
	t.Cleanup(func() { vllmMetalInstallURL = old })
	venv = filepath.Join(home, ".venv-vllm-metal")
	if err := os.MkdirAll(venv, 0o700); err != nil {
		t.Fatal(err)
	}
	return venv
}

// A download that fails is an error and costs the operator nothing.
func TestAFailedMetalInstallerDownloadKeepsTheEngine(t *testing.T) {
	venv := metalWorld(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	if err := installVLLMMetal(context.Background(), io.Discard); err == nil {
		t.Error("a failed download was reported as a successful install")
	}
	if _, err := os.Stat(venv); err != nil {
		t.Errorf("the working engine was removed: %v", err)
	}
}

func TestTheDownloadedMetalInstallerRunsOnAFreshVenv(t *testing.T) {
	venv := metalWorld(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "test ! -e \"$HOME/.venv-vllm-metal\" && echo ran > \"$HOME/ran\"\n")
	})
	if err := installVLLMMetal(context.Background(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(venv), "ran")); err != nil {
		t.Errorf("the installer did not run: %v", err)
	}
}
