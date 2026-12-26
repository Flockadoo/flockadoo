//go:build !windows

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// program writes an executable script at path, whose folder it makes.
func program(t *testing.T, path, script string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// emptyMachine is a home and a PATH folder with nothing in them.
func emptyMachine(t *testing.T) (home, onPath string) {
	t.Helper()
	home, onPath = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", onPath)
	return home, onPath
}

func TestAnNVIDIAMachineIsKnownByNvidiaSMI(t *testing.T) {
	_, onPath := emptyMachine(t)
	if HasNVIDIA() {
		t.Error("HasNVIDIA without nvidia-smi")
	}
	program(t, filepath.Join(onPath, "nvidia-smi"), "#!/bin/sh\n")
	if !HasNVIDIA() {
		t.Error("HasNVIDIA = false with nvidia-smi on the PATH")
	}
}

// Each engine is found on the PATH, and where setup installs it first.
func TestTheInstalledEngineIsFoundBeforeThePath(t *testing.T) {
	for kind, where := range map[Kind]struct{ name, installed string }{
		KindVLLM:      {"vllm", ".venv-vllm/bin/vllm"},
		KindVLLMMetal: {"vllm", ".venv-vllm-metal/bin/vllm"},
		KindLlamaCpp:  {"llama-server", ".local/share/flockadoo/llama.cpp/llama-server"},
	} {
		t.Run(string(kind), func(t *testing.T) {
			home, onPath := emptyMachine(t)
			installed := filepath.Join(home, where.installed)

			if got := Detect(kind); got != (Detected{Kind: kind}) {
				t.Errorf("nothing installed: %+v", got)
			}
			if got := BinPath(kind, ""); got != installed {
				t.Errorf("nothing installed: BinPath = %q, want where setup puts it, %s", got, installed)
			}

			other := program(t, filepath.Join(onPath, where.name), "#!/bin/sh\n")
			if got := Detect(kind); got != (Detected{Kind: kind, Bin: other, Found: true}) {
				t.Errorf("on the PATH: %+v, want %s", got, other)
			}

			program(t, installed, "#!/bin/sh\n")
			if got := Detect(kind); got != (Detected{Kind: kind, Bin: installed, Found: true}) {
				t.Errorf("installed and on the PATH: %+v, want %s", got, installed)
			}
			if got := ResolveBin(kind, "/no/such/engine"); got != installed {
				t.Errorf("ResolveBin of a missing program = %q, want %s", got, installed)
			}
			if got := BinPath(kind, "/no/such/engine"); got != installed {
				t.Errorf("BinPath of a missing program = %q, want %s", got, installed)
			}

			program(t, installed, "#!/no/such/python\n")
			if got := Detect(kind); got.Found || got.Bin != installed || !strings.Contains(got.Unusable, "/no/such/python") {
				t.Errorf("broken install: %+v, want it unusable for /no/such/python", got)
			}
		})
	}
}

// Without a home there is no install folder to name.
func TestWithoutAHomeTheConfiguredNameIsKept(t *testing.T) {
	emptyMachine(t)
	t.Setenv("HOME", "")
	for kind, name := range map[Kind]string{KindVLLM: "vllm", KindVLLMMetal: "vllm", KindLlamaCpp: "llama-server"} {
		if got := BinPath(kind, "my-engine"); got != "my-engine" {
			t.Errorf("%s: BinPath = %q, want my-engine", kind, got)
		}
		if got := BinPath(kind, ""); got != name {
			t.Errorf("%s: BinPath = %q, want %s", kind, got, name)
		}
	}
}

// The printed command works from any folder, so its path is absolute even
// when HOME is not.
func TestThePrintedPathIsAbsolute(t *testing.T) {
	home, _ := emptyMachine(t)
	program(t, filepath.Join(home, ".venv-vllm", "bin", "vllm"), "#!/bin/sh\n")
	t.Chdir(home)
	t.Setenv("HOME", ".")
	if got := BinPath(KindVLLM, ""); !filepath.IsAbs(got) {
		t.Errorf("BinPath = %q, want an absolute path", got)
	}
}

func TestWhichScriptsCanRun(t *testing.T) {
	for script, want := range map[string]bool{
		"# a script without an interpreter\n": true,
		"#!/bin/sh -e\n":                      true,
		"#!/usr/bin/env -S sh -e\n":           true,
		"#!/usr/bin/env\n":                    true, // env itself exists
		"#!/usr/bin/env -S\n":                 false,
		"#!/usr/bin/env no-such-program\n":    false,
		"#!":                                  false,
		"#!\n/bin/sh\n":                       false,
	} {
		if got := runnableBin(program(t, filepath.Join(t.TempDir(), "vllm"), script)); got != want {
			t.Errorf("%q: runnable = %v, want %v", script, got, want)
		}
	}
	dir := t.TempDir()
	if runnableBin(dir) || runnableBin(filepath.Join(dir, "missing")) {
		t.Error("a folder or a missing file is runnable")
	}
}

func TestTheEngineLogsPlace(t *testing.T) {
	home, _ := emptyMachine(t)
	if got, want := LogPath(""), filepath.Join(home, ".local", "state", "flockadoo", "log", "engine.log"); got != want {
		t.Errorf("LogPath = %q, want %q", got, want)
	}
	if got := LogPath("/logs"); got != "/logs/engine.log" {
		t.Errorf("LogPath(/logs) = %q", got)
	}
}

// Only a program that is there and cannot run is called broken.
func TestAMissingEngineIsNotCalledBroken(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "vllm")
	_, err := StartDetached(Spec{Bin: bin}, filepath.Join(t.TempDir(), "engine.log"))
	if err == nil || strings.HasSuffix(err.Error(), ")") {
		t.Errorf("StartDetached = %v, want the plain start error", err)
	}
}
