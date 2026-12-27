//go:build !windows

package compat

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// onlyProgram makes a script the only program on PATH.
func onlyProgram(t *testing.T, name, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func systemProfiler(t *testing.T, output string) {
	t.Helper()
	onlyProgram(t, "system_profiler", `[ "$1" = SPDisplaysDataType ] || exit 1
echo '`+output+`'
`)
}

const (
	appleDisplays = `Graphics/Displays:

    Apple M4:

      Chipset Model: Apple M4
      Type: GPU
      Bus: Built-In
      Total Number of Cores: 10
      Vendor: Apple (0x106b)`
	intelDisplays = `Graphics/Displays:

    Intel Iris Plus Graphics 655:

      Chipset Model: Intel Iris Plus Graphics 655
      VRAM (Dynamic, Max): 1536 MB`
)

// The free memory comes from this machine's /usr/bin/vm_stat, if it has one,
// so it is not checked here.
func TestAnAppleSiliconMacIsUnifiedMemory(t *testing.T) {
	for _, tc := range []struct{ name, arch, displays, want string }{
		{"native", "arm64", appleDisplays, "Apple M4 (10 cores)"},
		{"under Rosetta", "amd64", appleDisplays, "Apple M4 (10 cores)"},
		{"a name without Apple", "arm64", "Chipset Model: M9\nTotal Number of Cores: many", "M9"},
	} {
		systemProfiler(t, tc.displays)
		hw := &Hardware{OS: "darwin", Arch: tc.arch, SystemRAMBytes: 100 * gib}
		if err := detectDarwin(t.Context(), hw); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if hw.ProductName != tc.want || hw.GPUCount != 1 || hw.MemoryKind != MemoryUnified || !hw.UnifiedMemory {
			t.Errorf("%s: %q, %d GPUs, %s memory", tc.name, hw.ProductName, hw.GPUCount, hw.MemoryKind)
		}
		if hw.MemoryTotalBytes != 100*gib || hw.UsableBytes != 65*gib {
			t.Errorf("%s: total %d usable %d, want 65 of 100 GiB", tc.name, hw.MemoryTotalBytes, hw.UsableBytes)
		}
	}
}

func TestAnAppleSiliconMacOfUnknownMemoryIsAnError(t *testing.T) {
	systemProfiler(t, appleDisplays)
	err := detectDarwin(t.Context(), &Hardware{OS: "darwin", Arch: "arm64"})
	if err == nil || !strings.Contains(err.Error(), "system RAM is unknown") {
		t.Errorf("err %v, want the memory unknown", err)
	}
}

func TestAnIntelMacIsScoredOnTheSystemsMemory(t *testing.T) {
	systemProfiler(t, intelDisplays)
	hw := &Hardware{OS: "darwin", Arch: "amd64", SystemRAMBytes: 100 * gib}
	if err := detectDarwin(t.Context(), hw); err != nil {
		t.Fatal(err)
	}
	if hw.ProductName != "Intel Iris Plus Graphics 655" || hw.MemoryKind != MemorySystem || hw.UsableBytes != 70*gib {
		t.Errorf("%q: usable %d of %s memory", hw.ProductName, hw.UsableBytes, hw.MemoryKind)
	}
	if want := []string{"Intel Mac GPU VRAM not exposed; scoring against system RAM"}; !slices.Equal(hw.Warnings, want) {
		t.Errorf("warnings %q, want %q", hw.Warnings, want)
	}
}

// Without a chipset the GPU is called by the heading above its details.
func TestAMacsGPUWithoutAChipsetHasItsHeadingsName(t *testing.T) {
	for displays, want := range map[string]string{
		"    Apple M4:\n      Type: GPU\n      Displays:\n        LG": "Apple M4",
		"Type: GPU\nBus: Built-In":                                    "Unknown macOS GPU",
		"":                                                            "Unknown macOS GPU",
	} {
		systemProfiler(t, displays)
		if name, cores, err := parseSystemProfilerGPU(t.Context()); err != nil || name != want || cores != 0 {
			t.Errorf("%q: %q with %d cores, %v; want %q", displays, name, cores, err, want)
		}
	}
}

func TestAMacWithoutSystemProfilerIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := detectDarwin(t.Context(), &Hardware{}); err == nil || !strings.HasPrefix(err.Error(), "system_profiler not found: ") {
		t.Errorf("err %v, want system_profiler not found", err)
	}
	onlyProgram(t, "system_profiler", "echo 'Chipset Model: Apple M4'; exit 3")
	if err := detectDarwin(t.Context(), &Hardware{}); err == nil || err.Error() != "system_profiler: exit status 3" {
		t.Errorf("err %v, want its exit status", err)
	}
}

func TestTheCUDAVersionIsReadFromTheHeader(t *testing.T) {
	const header = "| NVIDIA-SMI 580.95.05    Driver Version: 580.95.05    CUDA Version: 13.0     |"
	for body, want := range map[string]string{
		"echo '+----+'\necho '" + header + "'":  "13.0",
		"echo '" + header + "'\nexit 9":         "",
		"echo '| NVIDIA-SMI 580.95.05 |'":       "",
		"echo '| NVIDIA-SMI    CUDA Version: '": "",
	} {
		onlyProgram(t, "nvidia-smi", body)
		if got := queryCUDAVersion(t.Context()); got != want {
			t.Errorf("%s\ngives %q, want %q", body, got, want)
		}
	}
}
