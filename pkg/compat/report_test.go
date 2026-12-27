package compat

import (
	"bytes"
	"strings"
	"testing"
)

func TestTheReportIsSortedBestFirst(t *testing.T) {
	row := func(alias, service string, status FitStatus, name string) ModelResult {
		return ModelResult{Alias: alias, ServiceType: service, Status: status, DisplayName: name}
	}
	report := BuildReport(nil, []ModelResult{
		row("a", "vllm", StatusTooLarge, "1"),
		row("a", "vllm", StatusUnknown, "2"),
		row("a", "vllm", StatusTight, "3"),
		row("a", "vllm", StatusFits, "4"),
		row("b", "vllm", StatusRunsWell, "5"),
		row("a", "vllm", StatusRunsWell, "6"),
		row("a", "vllm", StatusRunsWell, "7"), // equal rows keep their order
		row("z", "llama_cpp", StatusRunsWell, "8"),
	}, true)
	var order strings.Builder
	for _, m := range report.Models {
		order.WriteString(m.DisplayName)
	}
	if want := "86754321"; order.String() != want {
		t.Errorf("order %s, want %s: by status, service type and alias", order.String(), want)
	}
	if want := (Summary{RunsWell: 4, Fits: 1, Tight: 1, TooLarge: 1, Unknown: 1, Total: 8}); report.Summary != want {
		t.Errorf("summary %+v, want %+v", report.Summary, want)
	}
	if report.Hardware.OS != "" {
		t.Errorf("hardware %+v, want none", report.Hardware)
	}
	if got := BuildReport(&Hardware{OS: "linux"}, nil, true); got.Hardware.OS != "linux" {
		t.Errorf("hardware %+v, want the machine's", got.Hardware)
	}
}

func TestTheTableShowsWhatIsKnown(t *testing.T) {
	const alias48 = "org/a-model-with-a-name-of-just-forty-eight-char"
	full := Report{
		Hardware: Hardware{
			OS: "linux", Arch: "amd64", ProductName: "NVIDIA A", GPUCount: 2, DriverVersion: "580.1", CUDAVersion: "13.0",
			MemoryKind: MemoryVRAM, SystemRAMBytes: 64 * gib, MemoryTotalBytes: 24 * gib, MemoryFreeBytes: 20 * gib, UsableBytes: 24 * gib,
			Warnings: []string{"two GPUs"},
		},
		Models: []ModelResult{
			{Alias: alias48, ServiceType: "vllm", Status: StatusTooLarge, MinSizeBytes: 40 * gib, RequiredBytes: 60 * gib},
			{Alias: alias48 + "s", ServiceType: "vllm", Status: StatusUnknown},
		},
		Summary: Summary{RunsWell: 1, Fits: 2, Tight: 3, TooLarge: 4, Unknown: 5, Total: 15},
	}
	for _, tc := range []struct {
		name   string
		report Report
		want   string
	}{
		{"everything", full, `Hardware
  OS/Arch:        linux/amd64
  GPU:            NVIDIA A
  GPU count:      2
  Driver:         580.1
  CUDA:           13.0
  Memory kind:    vram
  System RAM:     64.00 GiB
  Memory total:   24.00 GiB
  Memory free:    20.00 GiB
  Usable (score): 24.00 GiB
  warning: two GPUs

Summary: 1 runs_well, 2 fits, 3 tight, 4 too_large, 5 unknown (15 total)

#  STATUS     SERVICE  MODEL                                             WEIGHTS    VRAM REQUIRED
1  too_large  vllm     org/a-model-with-a-name-of-just-forty-eight-char  40.00 GiB  60.00 GiB
2  unknown    vllm     org/a-model-with-a-name-of-just-forty-eight-c...  0 B        0 B
`},
		{"nothing", Report{Hardware: Hardware{OS: "darwin", Arch: "arm64", CUDAVersion: "N/A", MemoryKind: MemorySystem}}, `Hardware
  OS/Arch:        darwin/arm64
  GPU:            -
  Memory kind:    system
  Usable (score): 0 B

Summary: 0 runs_well, 0 fits, 0 tight, 0 too_large, 0 unknown (0 total)

No models to display.
`},
	} {
		var buf bytes.Buffer
		if err := WriteTable(&buf, tc.report); err != nil {
			t.Fatal(err)
		}
		if buf.String() != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, buf.String(), tc.want)
		}
	}
}
