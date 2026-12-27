//go:build !windows

package gpu

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// onlyTools makes PATH a folder holding just these programs, given as shell
// script bodies, so no test asks the machine's own GPU. It returns the folder.
func onlyTools(t *testing.T, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

// A machine without its vendor's tool gets an error, not a monitor that fails
// at every query.
func TestAMonitorNeedsTheVendorsTool(t *testing.T) {
	ours, other := "nvidia-smi", "system_profiler"
	if runtime.GOOS == "darwin" {
		ours, other = other, ours
	}
	onlyTools(t, map[string]string{other: "exit 0"})
	if m, err := NewMonitor(); err == nil || m != nil {
		t.Errorf("without %s: %v, %v; want an error", ours, m, err)
	}
	onlyTools(t, map[string]string{ours: "exit 0"})
	m, err := NewMonitor()
	if err != nil {
		t.Fatal(err)
	}
	if m.cacheTTL != time.Second {
		t.Errorf("results are cached for %v, want 1s", m.cacheTTL)
	}
}

func TestTheGPUIsReadFromNvidiaSMI(t *testing.T) {
	onlyTools(t, map[string]string{
		"nvidia-smi": `[ "$*" = "-x -q" ] || exit 2
echo '` + string(nvidiaDoc("NVIDIA A100", "40960 MiB", "1024 MiB", "39936 MiB")) + `'`,
	})
	info, err := (&Monitor{}).GetGPUInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.ProductName != "NVIDIA A100" || info.MemoryTotal != 40960 {
		t.Errorf("got %+v", info)
	}
}

// What a failing nvidia-smi printed is not used, even if it reads well.
func TestAFailingNvidiaSMIIsAnError(t *testing.T) {
	onlyTools(t, map[string]string{
		"nvidia-smi": "echo '" + string(nvidiaDoc("NVIDIA A100", "40960 MiB", "1024 MiB", "39936 MiB")) + "'\nexit 9",
	})
	info, err := (&Monitor{}).GetGPUInfo(t.Context())
	if err == nil || !strings.Contains(err.Error(), "failed to run nvidia-smi") {
		t.Errorf("got %+v, %v; want nvidia-smi's failure", info, err)
	}
}

// The chip's name is asked once (system_profiler is slow), its use and memory
// at every query. 20% is not busy yet.
func TestAMacsGPUIsReadFromItsTools(t *testing.T) {
	dir := onlyTools(t, map[string]string{
		"system_profiler": `echo asked >> "${0%/*}/asked"
echo '      Chipset Model: Apple M4 Max
      Total Number of Cores: 40'`,
		"ioreg": `echo '"Device Utilization %"=20,"In use system memory"=1073741824'`,
		"sysctl": `case "$2" in
hw.memsize) echo 68719476736 ;;
iogpu.wired_limit_mb) echo 0 ;;
*) exit 1 ;;
esac`,
	})
	m := &Monitor{isMacOS: true}
	for range 2 {
		info, err := m.queryGPUInfo(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if info.ProductName != "Apple M4 Max (40 cores)" || info.Utilization != 20 || info.IsBusy {
			t.Errorf("got %+v, want an idle Apple M4 Max (40 cores) at 20%%", info)
		}
		if info.MemoryTotal != 49152 || info.MemoryUsed != 1024 || info.MemoryFree != 48128 {
			t.Errorf("memory %d, used %d, free %d MiB; want 49152, 1024, 48128", info.MemoryTotal, info.MemoryUsed, info.MemoryFree)
		}
	}
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(asked), "asked"); n != 1 {
		t.Errorf("system_profiler ran %d times, want 1", n)
	}
}

// A failed name lookup is an error and is asked again at the next query.
func TestAMacsFailedNameLookupIsNotKept(t *testing.T) {
	m := &Monitor{isMacOS: true}
	onlyTools(t, map[string]string{"system_profiler": "exit 1"})
	if info, err := m.queryGPUInfo(t.Context()); err == nil {
		t.Errorf("got %+v, want system_profiler's failure", info)
	}
	onlyTools(t, map[string]string{"system_profiler": "echo '      Chipset Model: Apple M4'"})
	info, err := m.queryGPUInfo(t.Context())
	if err != nil || info.ProductName != "Apple M4" {
		t.Errorf("got %+v, %v; want Apple M4", info, err)
	}
}
