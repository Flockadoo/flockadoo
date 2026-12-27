package compat

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const mib = int64(1 << 20)

var errExit = errors.New("exit status 1")

// nvidiaRows is the machine nvidia-smi describes in rows.
func nvidiaRows(t *testing.T, rows ...string) *Hardware {
	t.Helper()
	hw := &Hardware{OS: "linux"}
	if err := nvidiaHardware(hw, strings.Join(rows, "\n"), "13.0", gb10Mem); err != nil {
		t.Fatal(err)
	}
	return hw
}

func TestOneGPUIsScoredOnItsOwnMemory(t *testing.T) {
	// The query's last field, the uuid, is not needed.
	hw := nvidiaRows(t, "NVIDIA A, 580.1, 20480, 10240, 10240")
	if hw.MemoryTotalBytes != 20480*mib || hw.MemoryUsedBytes != 10240*mib || hw.MemoryFreeBytes != 10240*mib || hw.UsableBytes != 20480*mib {
		t.Errorf("total %d used %d free %d usable %d", hw.MemoryTotalBytes, hw.MemoryUsedBytes, hw.MemoryFreeBytes, hw.UsableBytes)
	}
	if hw.GPUCount != 1 || hw.MixedGPUs || len(hw.Warnings) != 0 {
		t.Errorf("count %d mixed %v warnings %q, want one GPU and nothing to warn about with half of it free", hw.GPUCount, hw.MixedGPUs, hw.Warnings)
	}
}

func TestLittleFreeVRAMIsWarnedAbout(t *testing.T) {
	hw := nvidiaRows(t, "NVIDIA A, 580.1, 20480, 15360, 5120, GPU-1")
	want := []string{"free VRAM (5.0 GiB) is much lower than total (20.0 GiB); models may not load until memory is freed"}
	if !slices.Equal(hw.Warnings, want) {
		t.Errorf("warnings %q, want %q", hw.Warnings, want)
	}
}

func TestSeveralGPUsAreScoredOnTheLargest(t *testing.T) {
	const small, large, other = "NVIDIA A, 580.1, 10240, 0, 10240, GPU-1", "NVIDIA B, 580.1, 20480, 0, 20480, GPU-2", "NVIDIA C, 580.1, 20480, 0, 20480, GPU-3"
	for _, tc := range []struct {
		name  string
		rows  []string
		best  string
		mixed bool
	}{
		{"the largest is second", []string{small, large}, "NVIDIA B", true},
		{"the largest is first", []string{large, small}, "NVIDIA B", true},
		{"two names of one size", []string{large, other}, "NVIDIA B", true},
		{"one name in two sizes", []string{large, strings.Replace(small, "NVIDIA A", "NVIDIA B", 1)}, "NVIDIA B", true},
		{"another between two of a kind", []string{large, other, large}, "NVIDIA B", true},
		{"two of a kind", []string{large, large}, "NVIDIA B", false},
		{"one that does not report its memory", []string{gb10CSV, large, large}, "NVIDIA B", false},
	} {
		hw := nvidiaRows(t, tc.rows...)
		if hw.ProductName != tc.best || hw.UsableBytes != 20480*mib || hw.MemoryKind != MemoryVRAM || hw.MixedGPUs != tc.mixed {
			t.Errorf("%s: %s, usable %d of %s, mixed %v", tc.name, hw.ProductName, hw.UsableBytes, hw.MemoryKind, hw.MixedGPUs)
		}
	}
	want := []string{"2 GPUs detected; scoring against largest single GPU (20.0 GiB)"}
	if hw := nvidiaRows(t, small, large); !slices.Equal(hw.Warnings, want) {
		t.Errorf("warnings %q, want %q", hw.Warnings, want)
	}
}

func TestNoGPUInTheAnswerIsAnError(t *testing.T) {
	for _, csv := range []string{"", "No devices were found"} {
		if err := nvidiaHardware(&Hardware{}, csv, "", gb10Mem); err == nil || err.Error() != "nvidia-smi returned no GPUs" {
			t.Errorf("%q: err %v, want no GPUs", csv, err)
		}
	}
}

// A page size of 0 is not a reading, and neither is the output of a vm_stat
// that failed.
func TestAVMStatThatCannotBeTrustedGivesNoReading(t *testing.T) {
	good := string(macminiVMStat(t))
	if got, err := macFreeMemory(strings.Replace(good, "of 16384 bytes", "of 0 bytes", 1)); err == nil {
		t.Errorf("macFreeMemory = %d with a page size of 0, want an error", got)
	}
	hw := appleM4()
	setMacFreeMemory(hw, []byte(good), errExit)
	if hw.MemoryFreeBytes != 0 || !slices.Equal(hw.Warnings, []string{"free memory not read (vm_stat: exit status 1)"}) {
		t.Errorf("free %d, warnings %q; want no reading and the reason", hw.MemoryFreeBytes, hw.Warnings)
	}
	hw = appleM4()
	setMacFreeMemory(hw, []byte("nonsense"), nil)
	if hw.MemoryFreeBytes != 0 || !slices.Equal(hw.Warnings, []string{"free memory not read (vm_stat: vm_stat output has no page size)"}) {
		t.Errorf("free %d, warnings %q; want no reading and the reason", hw.MemoryFreeBytes, hw.Warnings)
	}
}

func TestTheSystemsMemoryIsScoredWithRoomForTheSystem(t *testing.T) {
	hw := &Hardware{SystemRAMBytes: 100 * gib, GPUCount: 1, MemoryFreeBytes: 1, MemoryUsedBytes: 1, UnifiedMemory: true}
	fallbackSystemMemory(hw, "why")
	if hw.MemoryKind != MemorySystem || hw.UnifiedMemory || hw.MemoryTotalBytes != 100*gib || hw.UsableBytes != 70*gib || hw.MemoryFreeBytes != 0 || hw.MemoryUsedBytes != 0 {
		t.Errorf("%+v, want 70 of the system's 100 GiB and no free reading", hw)
	}
	if hw.ProductName != "CPU / unknown GPU" || hw.GPUCount != 1 || !slices.Equal(hw.Warnings, []string{"why"}) {
		t.Errorf("product %q, %d GPUs, warnings %q", hw.ProductName, hw.GPUCount, hw.Warnings)
	}
	named := &Hardware{ProductName: "AMD Radeon"}
	fallbackSystemMemory(named, "")
	if named.ProductName != "AMD Radeon" || len(named.Warnings) != 0 {
		t.Errorf("product %q, warnings %q; want the name kept and none", named.ProductName, named.Warnings)
	}
}
