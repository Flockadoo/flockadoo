//go:build !windows

package compat

import (
	"os"
	"path/filepath"
	"testing"
)

// macOS lists the GPUs below the heading "Graphics/Displays:", each under a heading with its own name.
// The list's heading is never a GPU's name.
func TestAMacsGPUIsNotNamedAfterTheList(t *testing.T) {
	for displays, want := range map[string]string{
		"Graphics/Displays:\n\n    Intel Iris Plus Graphics 655:\n\n      Type: GPU":                "Intel Iris Plus Graphics 655",
		"Graphics/Displays:\n\n    Display:\n\n      Chipset Model: Intel Iris Plus Graphics 655\n": "Intel Iris Plus Graphics 655",
		"Graphics/Displays:\n\n":                "Unknown macOS GPU",
		"Graphics/Displays:\n\n      Type: GPU": "Unknown macOS GPU",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "system_profiler"), []byte("#!/bin/sh\necho '"+displays+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		name, _, err := parseSystemProfilerGPU(t.Context())
		if err != nil || name != want {
			t.Errorf("%q: %q, %v; want %q", displays, name, err, want)
		}
	}
}

// The chipset names the GPU, and its cores are counted.
func TestAMacsGPUHasItsChipsetsNameAndCores(t *testing.T) {
	const displays = "Graphics/Displays:\n\n    Apple M4:\n\n      Chipset Model: Apple M4\n      Total Number of Cores: 10\n      Displays:\n        LG:\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "system_profiler"), []byte("#!/bin/sh\necho '"+displays+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if name, cores, err := parseSystemProfilerGPU(t.Context()); err != nil || name != "Apple M4" || cores != 10 {
		t.Errorf("%q with %d cores, %v", name, cores, err)
	}
}
