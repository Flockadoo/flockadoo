package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// memoryHosts answers mem:// addresses. No request to one leaves the process,
// so a synctest clock times everything the client does with it.
type memoryHosts struct {
	once  sync.Once
	next  atomic.Int64
	hosts sync.Map // host -> http.Handler
}

var memory memoryHosts

func (m *memoryHosts) RoundTrip(r *http.Request) (*http.Response, error) {
	h, ok := m.hosts.Load(r.URL.Host)
	if !ok {
		return nil, fmt.Errorf("mem://%s: connection refused", r.URL.Host)
	}
	in := r.Clone(r.Context())
	if in.Body == nil {
		in.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	h.(http.Handler).ServeHTTP(rec, in)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

// serveInMemory is the address of a server that answers with h.
func serveInMemory(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	memory.once.Do(func() { http.DefaultTransport.(*http.Transport).RegisterProtocol("mem", &memory) })
	host := fmt.Sprintf("host%d", memory.next.Add(1))
	memory.hosts.Store(host, h)
	t.Cleanup(func() { memory.hosts.Delete(host) })
	return "mem://" + host
}

// observeLogs records what the client logs from here on.
func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
	t.Cleanup(func() { logger.SetDefaultLogger(nil) })
	return logs
}

// emptyHome is a home folder with nothing in it, and a platform address that
// no environment variable overrides. Standard input is not a terminal, so
// nothing can ask a question.
func emptyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HF_HUB_CACHE", filepath.Join(home, "hub"))
	for _, name := range []string{"FLOCKADOO_URL", "FLOCKADOO_IN_DOCKER", "SUDO_USER"} {
		t.Setenv(name, "")
	}
	// An empty file, not /dev/null: the client takes that for a terminal.
	empty, err := os.Create(filepath.Join(t.TempDir(), "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	in := os.Stdin
	os.Stdin = empty
	t.Cleanup(func() {
		os.Stdin = in
		_ = empty.Close()
	})
	return home
}

// output runs f and returns what it printed.
func output(t *testing.T, f func()) (stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	open := func(name string) *os.File {
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	read := func(file *os.File) string {
		_ = file.Close()
		b, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	outFile, errFile := open("stdout"), open("stderr")
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		stdout, stderr = read(outFile), read(errFile)
	}()
	f()
	return "", ""
}

// writeConfig saves body as a config file in dir.
func writeConfig(t *testing.T, dir, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
