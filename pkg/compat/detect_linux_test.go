package compat

import (
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/hardware"
)

func detected(t *testing.T) (*Hardware, int64) {
	t.Helper()
	hw, err := Detect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := hardware.ReadMemInfo()
	if err != nil {
		t.Fatal(err)
	}
	if hw.OS != "linux" || hw.SystemRAMBytes != mem.Total {
		t.Errorf("%s with %d bytes of memory, want linux with %d", hw.OS, hw.SystemRAMBytes, mem.Total)
	}
	return hw, mem.Total
}

// nvidiaSMI answers the GPU query with row and anything else with the header.
func nvidiaSMI(t *testing.T, row string) {
	t.Helper()
	onlyProgram(t, "nvidia-smi", `case "$1" in
--query-gpu*) echo '`+row+`' ;;
*) echo '| CUDA Version: 13.0 |' ;;
esac
`)
}

func TestDetectReadsTheGPU(t *testing.T) {
	nvidiaSMI(t, "NVIDIA A, 580.1, 20480, 0, 20480, GPU-1")
	hw, _ := detected(t)
	if hw.ProductName != "NVIDIA A" || hw.CUDAVersion != "13.0" || hw.MemoryKind != MemoryVRAM || hw.UsableBytes != 20480*mib || len(hw.Warnings) != 0 {
		t.Errorf("%+v, want the GPU's 20 GiB and no warning", hw)
	}
}

func TestDetectWithoutAGPUUsesTheSystemsMemory(t *testing.T) {
	const slow = "NVIDIA GPU not detected; scoring against system RAM (slow/CPU path)"
	t.Setenv("PATH", t.TempDir())
	hw, total := detected(t)
	if hw.MemoryKind != MemorySystem || hw.MemoryTotalBytes != total || hw.UsableBytes != int64(float64(total)*0.70) || hw.GPUCount != 0 {
		t.Errorf("%+v, want 0.70 of the system's memory", hw)
	}
	if len(hw.Warnings) != 2 || !strings.HasPrefix(hw.Warnings[0], "nvidia-smi not found: ") || hw.Warnings[1] != slow {
		t.Errorf("warnings %q", hw.Warnings)
	}

	onlyProgram(t, "nvidia-smi", "echo 'NVIDIA A, 580.1, 20480, 0, 20480, GPU-1'; exit 9")
	if hw, _ = detected(t); !slices.Equal(hw.Warnings, []string{"nvidia-smi: exit status 9", slow}) || hw.MemoryKind != MemorySystem {
		t.Errorf("%s memory, warnings %q; want a failed nvidia-smi not believed", hw.MemoryKind, hw.Warnings)
	}
}

// A GPU that reports 0 MiB leaves nothing to score against.
func TestDetectWithAGPUOfNoMemoryUsesTheSystemsMemory(t *testing.T) {
	nvidiaSMI(t, "NVIDIA A, 580.1, 0, 0, 0, GPU-1")
	hw, total := detected(t)
	if hw.ProductName != "NVIDIA A" || hw.MemoryKind != MemorySystem || hw.MemoryTotalBytes != total {
		t.Errorf("%+v, want the system's memory", hw)
	}
	if want := []string{"usable memory unset; falling back to system RAM"}; !slices.Equal(hw.Warnings, want) {
		t.Errorf("warnings %q, want %q", hw.Warnings, want)
	}
}
