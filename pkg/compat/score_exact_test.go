package compat

import (
	"errors"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/verify"
)

// Each status starts exactly at its limit.
func TestTheStatusChangesAtItsLimit(t *testing.T) {
	for ratio, want := range map[float64]FitStatus{
		0.499: StatusRunsWell, 0.50: StatusFits,
		0.749: StatusFits, 0.75: StatusTight,
		0.949: StatusTight, 0.95: StatusTooLarge,
	} {
		if got := statusForRatio(ratio); got != want {
			t.Errorf("%v of the usable memory is %s, want %s", ratio, got, want)
		}
	}
}

// Without a context a llama.cpp model needs 1.20 of its size, a vLLM one 1.50.
func TestTheReasonSaysWhatTheVerdictRestsOn(t *testing.T) {
	const slow = "; CPU/system-RAM path — expect slow inference"
	gguf := func(size int64) verify.CatalogEntry {
		return verify.CatalogEntry{Alias: "m", ServiceType: "llama_cpp", MinSizeBytes: size}
	}
	withContext := func(e verify.CatalogEntry, tokens int64) verify.CatalogEntry {
		e.MaxModelLen, e.KVCacheBytesPerToken = &tokens, i64(1<<20)
		return e
	}
	vram := func(free int64) *Hardware {
		return &Hardware{MemoryKind: MemoryVRAM, UsableBytes: 20 * gib, MemoryFreeBytes: free}
	}
	system := &Hardware{MemoryKind: MemorySystem, UsableBytes: 20 * gib}
	unified := &Hardware{MemoryKind: MemoryUnified, UsableBytes: 20 * gib}
	for _, tc := range []struct {
		name   string
		hw     *Hardware
		entry  verify.CatalogEntry
		status FitStatus
		reason string
	}{
		{"no size", vram(0), gguf(0), StatusUnknown, "model size unavailable in catalog"},
		{"no hardware", nil, gguf(5 * gib), StatusUnknown, "usable memory unknown"},
		{"no usable memory", &Hardware{MemoryKind: MemoryVRAM}, gguf(5 * gib), StatusUnknown, "usable memory unknown"},
		{"with a context", vram(0), withContext(gguf(5*gib), 1024), StatusRunsWell, "needs ~7.00 GiB (incl. 1k context); usable 20.00 GiB (vram)"},
		{"with a context of 0", vram(0), withContext(verify.CatalogEntry{ServiceType: "vllm", MinSizeBytes: 5 * gib}, 0), StatusRunsWell, "needs ~7.50 GiB; usable 20.00 GiB (vram)"},
		{"tight", vram(0), gguf(15 * gib), StatusTight, "needs ~18.00 GiB; usable 20.00 GiB (vram); little headroom"},
		{"free VRAM unknown", vram(0), gguf(5 * gib), StatusRunsWell, "needs ~6.00 GiB; usable 20.00 GiB (vram)"},
		{"less VRAM free", vram(6*gib - 1), gguf(5 * gib), StatusRunsWell, "needs ~6.00 GiB; usable 20.00 GiB (vram); free VRAM currently 6.00 GiB"},
		{"just enough VRAM free", vram(6 * gib), gguf(5 * gib), StatusRunsWell, "needs ~6.00 GiB; usable 20.00 GiB (vram)"},
		{"too large for the GPU", vram(gib), gguf(20 * gib), StatusTooLarge, "needs ~24.00 GiB; usable 20.00 GiB (vram)"},
		{"fits the system's memory", system, gguf(10 * gib), StatusFits, "needs ~12.00 GiB; usable 20.00 GiB (system)" + slow},
		{"tight in the system's memory", system, gguf(15 * gib), StatusTight, "needs ~18.00 GiB; usable 20.00 GiB (system); little headroom" + slow},
		{"too large for the system's memory", system, gguf(20 * gib), StatusTooLarge, "needs ~24.00 GiB; usable 20.00 GiB (system)"},
		{"fits unified memory", unified, gguf(10 * gib), StatusFits, "needs ~12.00 GiB; usable 20.00 GiB (unified)"},
		{"tight in unified memory", unified, gguf(15 * gib), StatusTight, "needs ~18.00 GiB; usable 20.00 GiB (unified); little headroom; Apple Silicon unified memory is shared with the OS"},
	} {
		got := ScoreModel(tc.hw, tc.entry)
		if got.Status != tc.status || got.Reason != tc.reason {
			t.Errorf("%s: %s, %q\nwant %s, %q", tc.name, got.Status, got.Reason, tc.status, tc.reason)
		}
		if tc.hw != nil && got.UsableBytes != tc.hw.UsableBytes {
			t.Errorf("%s: usable %d, want the machine's %d", tc.name, got.UsableBytes, tc.hw.UsableBytes)
		}
	}
}

func TestAModelWithoutADisplayNameIsShownByItsAlias(t *testing.T) {
	for name, want := range map[string]string{"": "org/m", "Model M": "Model M"} {
		if got := ScoreModel(nil, verify.CatalogEntry{Alias: "org/m", DisplayName: name}); got.DisplayName != want {
			t.Errorf("display name %q is shown as %q, want %q", name, got.DisplayName, want)
		}
	}
}

func TestSizesAndContextsInWords(t *testing.T) {
	for n, want := range map[int64]string{
		-5: "0 B", 0: "0 B", 1023: "1023 B", 1 << 10: "1 KiB", 3 << 10: "3 KiB",
		1 << 20: "1.0 MiB", 5 << 19: "2.5 MiB", 1 << 30: "1.00 GiB", 1 << 40: "1.00 TiB", 3 << 39: "1.50 TiB",
	} {
		if got := formatBytes(n); got != want {
			t.Errorf("%d bytes is %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0", 512: "512", 1024: "1k", 1536: "1536", 32768: "32k"} {
		if got := formatContextTokens(n); got != want {
			t.Errorf("%d tokens is %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{512: "512", 1024: "1,024", 131072: "131,072", 1048576: "1,048,576"} {
		if got := groupDigits(n); got != want {
			t.Errorf("%d is %q, want %q", n, got, want)
		}
	}
}

func TestAModelThatNeedsExactlyTheFreeMemoryStarts(t *testing.T) {
	gguf := verify.CatalogEntry{Alias: "m", ServiceType: "llama_cpp", MinSizeBytes: 10 * gib}
	if err := StartCheck(dedicatedGPU(12*gib), gguf, 0); err != nil {
		t.Errorf("StartCheck = %v, want nil: it needs 12 GiB and 12 are free", err)
	}
	if err := StartCheck(dedicatedGPU(12*gib-1), gguf, 0); err == nil {
		t.Error("StartCheck = nil with a byte too little")
	}
}

// Without the size of the weights the need is unknown, whatever the context
// alone would take.
func TestAContextAloneRefusesNothing(t *testing.T) {
	entry := model14
	entry.MinSizeBytes = 0
	if err := StartCheck(dedicatedGPU(gib), entry, 0); err != nil {
		t.Errorf("StartCheck = %v, want nil", err)
	}
}

// The refusal names a context only when the need was computed with one, and a
// share only when the engine gets one.
func TestARefusalNamesOnlyWhatItRestsOn(t *testing.T) {
	refusal := func(hw *Hardware, entry verify.CatalogEntry) DoesNotFit {
		t.Helper()
		err := StartCheck(hw, entry, 0)
		var dnf *DoesNotFit
		if !errors.As(err, &dnf) {
			t.Fatalf("%s: StartCheck = %v, want DoesNotFit", entry.Alias, err)
		}
		if named := strings.Contains(err.Error(), "-token context"); named != (dnf.Context > 0) {
			t.Errorf("%q names a context: %v, for one of %d", err, named, dnf.Context)
		}
		return *dnf
	}
	const vram, unified = MemoryVRAM, MemoryUnified
	free := dedicatedGPU(10 * gib)
	for _, tc := range []struct {
		entry verify.CatalogEntry
		want  DoesNotFit
	}{
		{verify.CatalogEntry{Alias: "no context", ServiceType: "vllm", MinSizeBytes: 10 * gib},
			DoesNotFit{Model: "no context", Need: 15 * gib, Free: 10 * gib, Kind: vram}},
		{verify.CatalogEntry{Alias: "another engine", ServiceType: "custom", MinSizeBytes: 20 * gib, MaxModelLen: i64(8192)},
			DoesNotFit{Model: "another engine", Need: 27 * gib, Free: 10 * gib, Kind: vram}},
		{verify.CatalogEntry{Alias: "a context", ServiceType: "llama_cpp", MinSizeBytes: 10 * gib, MaxModelLen: i64(1024), KVCacheBytesPerToken: i64(1 << 20)},
			DoesNotFit{Model: "a context", Need: 13 * gib, Free: 10 * gib, Context: 1024, Kind: vram}},
	} {
		if got := refusal(free, tc.entry); got != tc.want {
			t.Errorf("refusal %+v\nwant %+v", got, tc.want)
		}
	}

	gb10 := &Hardware{OS: "linux", MemoryKind: unified, GPUCount: 1, MemoryTotalBytes: gb10Total, MemoryFreeBytes: gb10Available}
	big := verify.CatalogEntry{Alias: "big", ServiceType: "vllm", MinSizeBytes: 100 * gib}
	want := DoesNotFit{Model: "big", Need: 150 * gib, Free: gb10Available, Kind: unified, Share: 0.81, Total: gb10Total, Usable: gb10Total * 81 / 100}
	if got := refusal(gb10, big); got != want {
		t.Errorf("refusal %+v\nwant %+v", got, want)
	}
}
