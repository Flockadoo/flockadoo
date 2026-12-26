package engine

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A flock worker opens no port, so it is found by its command line in /proc.
func TestAWorkerIsFoundByItsCommandLine(t *testing.T) {
	// Any process whose command line holds the address matches, so it is one
	// that only this test uses.
	master := "master-" + strconv.Itoa(os.Getpid())
	worker := []string{"serve", "org/m", "--headless", "--master-addr", master}
	if procHasWorker(worker) {
		t.Fatal("found before it started")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestOrphanHelperProcess$", "--"}, worker...)...)
	cmd.Env = append(os.Environ(), helperEnv+"=core")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	t.Cleanup(stop)

	// Linux fills in the command line just after exec, so Start can return first.
	for deadline := time.Now().Add(10 * time.Second); !procHasWorker(worker) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if !procHasWorker(worker) || !procHasWorker([]string{"--headless"}) {
		t.Error("the running worker was not found")
	}
	if procHasWorker([]string{"--headless", "--master-addr", master + "-other"}) {
		t.Error("another master's worker was taken for this one")
	}
	stop()
	if procHasWorker(worker) {
		t.Error("found after it stopped")
	}
}

// The llama.cpp install asks getconf for the glibc and downloads nothing on a
// Linux too old for the archives. Otherwise it asks for the pinned release.
func TestTheLlamaCppInstallChecksGlibcFirst(t *testing.T) {
	asked := noDownloads(t)
	_, onPath := emptyMachine(t)
	getconf := func(version string) {
		program(t, filepath.Join(onPath, "getconf"), "#!/bin/sh\necho glibc "+version+"\n")
	}

	getconf("2.35")
	if err := Install(t.Context(), KindLlamaCpp, "", io.Discard); err == nil || !strings.Contains(err.Error(), "2.35") {
		t.Errorf("glibc 2.35: %v, want a refusal", err)
	}
	if len(*asked) != 0 {
		t.Errorf("glibc 2.35: asked for %v", *asked)
	}

	getconf("2.39")
	if err := Install(t.Context(), KindLlamaCpp, "", io.Discard); !errors.Is(err, errNoDownloads) {
		t.Errorf("glibc 2.39: %v, want the refused download", err)
	}
	pin, err := loadLlamaPin()
	if err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || !strings.HasPrefix((*asked)[0], llamaReleases+"/"+pin.Tag+"/") {
		t.Errorf("asked for %v, want the first pinned archive", *asked)
	}

	t.Setenv("HOME", "")
	if err := Install(t.Context(), KindLlamaCpp, "", io.Discard); err == nil || errors.Is(err, errNoDownloads) {
		t.Errorf("without a home: %v, want a refusal before the download", err)
	}
}
