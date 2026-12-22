package compat

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/verify"
)

func TestScoreModelVRAMBoundaries(t *testing.T) {
	hw := &Hardware{
		MemoryKind:  MemoryVRAM,
		UsableBytes: 24 * 1024 * 1024 * 1024, // 24 GiB
	}

	cases := []struct {
		name string
		size int64
		svc  string
		want FitStatus
	}{
		{"runs_well", 6 * 1024 * 1024 * 1024, "vllm", StatusRunsWell},  // 6GiB * 1.50 = 9 < 12
		{"fits", 10 * 1024 * 1024 * 1024, "vllm", StatusFits},          // 10*1.50=15 < 18
		{"tight", 14 * 1024 * 1024 * 1024, "vllm", StatusTight},        // 14*1.50=21 < 22.8
		{"too_large", 16 * 1024 * 1024 * 1024, "vllm", StatusTooLarge}, // 16*1.50=24 >= 22.8
		{"unknown_size", 0, "vllm", StatusUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScoreModel(hw, verify.CatalogEntry{
				Alias:        "test/" + tc.name,
				ServiceType:  tc.svc,
				MinSizeBytes: tc.size,
				IsActive:     true,
			})
			if got.Status != tc.want {
				t.Fatalf("status=%s want=%s reason=%s required=%d usable=%d",
					got.Status, tc.want, got.Reason, got.RequiredBytes, got.UsableBytes)
			}
		})
	}
}

func TestScoreModelUnifiedMemoryReason(t *testing.T) {
	hw := &Hardware{
		MemoryKind:    MemoryUnified,
		UnifiedMemory: true,
		UsableBytes:   16 * 1024 * 1024 * 1024,
	}
	// Force tight: 9 GiB * 1.50 = 13.5 GiB on 16 GiB usable.
	got := ScoreModel(hw, verify.CatalogEntry{
		Alias:        "Qwen/Qwen2.5-7B-Instruct",
		ServiceType:  "vllm",
		MinSizeBytes: 9 * 1024 * 1024 * 1024,
		IsActive:     true,
	})
	if got.Status != StatusTight {
		t.Fatalf("status=%s want tight", got.Status)
	}
	if !strings.Contains(got.Reason, "Apple Silicon") {
		t.Fatalf("expected Apple Silicon note in reason: %s", got.Reason)
	}
}

func TestScoreModelSystemRAMSlowWarning(t *testing.T) {
	hw := &Hardware{
		MemoryKind:  MemorySystem,
		UsableBytes: 32 * 1024 * 1024 * 1024,
	}
	got := ScoreModel(hw, verify.CatalogEntry{
		Alias:        "small/model",
		ServiceType:  "vllm",
		MinSizeBytes: 4 * 1024 * 1024 * 1024,
		IsActive:     true,
	})
	if got.Status != StatusRunsWell {
		t.Fatalf("status=%s", got.Status)
	}
	if !strings.Contains(got.Reason, "slow") {
		t.Fatalf("expected slow warning: %s", got.Reason)
	}
}

func TestVLLMUsesHigherOverhead(t *testing.T) {
	hw := &Hardware{MemoryKind: MemoryVRAM, UsableBytes: 20 * 1024 * 1024 * 1024}
	size := int64(12 * 1024 * 1024 * 1024)
	plain := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "custom", MinSizeBytes: size})
	vllm := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "vllm", MinSizeBytes: size})
	if plain.RequiredBytes >= vllm.RequiredBytes {
		t.Fatalf("vllm required=%d should exceed default=%d", vllm.RequiredBytes, plain.RequiredBytes)
	}
}

func TestScoreModelContextKVScale(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	hw := &Hardware{MemoryKind: MemoryVRAM, UsableBytes: 24 * gib}
	size := int64(14 * gib) // ~Qwen 7B-class weights
	len8k := int64(8192)
	len32k := int64(32768)
	len128k := int64(131072)

	nullCtx := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "vllm", MinSizeBytes: size})
	ctx8 := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "vllm", MinSizeBytes: size, MaxModelLen: &len8k})
	ctx32 := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "vllm", MinSizeBytes: size, MaxModelLen: &len32k})
	ctx128 := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "vllm", MinSizeBytes: size, MaxModelLen: &len128k})

	if ctx32.RequiredBytes <= ctx8.RequiredBytes {
		t.Fatalf("32k required=%d should exceed 8k=%d", ctx32.RequiredBytes, ctx8.RequiredBytes)
	}
	if ctx128.RequiredBytes <= ctx32.RequiredBytes {
		t.Fatalf("128k required=%d should exceed 32k=%d", ctx128.RequiredBytes, ctx32.RequiredBytes)
	}
	// Flat 1.50 without catalog context stays conservative vs 8k/32k KV-aware.
	if ctx8.RequiredBytes >= nullCtx.RequiredBytes {
		t.Fatalf("8k KV-aware required=%d should be below flat 1.50=%d", ctx8.RequiredBytes, nullCtx.RequiredBytes)
	}
	if ctx128.Status != StatusTooLarge {
		t.Fatalf("14GiB @ 128k on 24GiB should be too_large, got %s required=%d", ctx128.Status, ctx128.RequiredBytes)
	}
	if !strings.Contains(ctx128.Reason, "context") {
		t.Fatalf("reason should mention context: %s", ctx128.Reason)
	}

	// 7B @ 128k must still fit a 96GB Mac (65% usable ≈ 62.4 GiB).
	mac := &Hardware{MemoryKind: MemoryUnified, UnifiedMemory: true, UsableBytes: 62 * gib}
	qwen7 := int64(14 * gib)
	mac128 := ScoreModel(mac, verify.CatalogEntry{Alias: "Qwen/Qwen2.5-7B-Instruct", ServiceType: "vllm", MinSizeBytes: qwen7, MaxModelLen: &len128k})
	if mac128.Status == StatusTooLarge {
		t.Fatalf("7B @ 128k on 62GiB usable should fit, got %s required=%d", mac128.Status, mac128.RequiredBytes)
	}

	other := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "custom", MinSizeBytes: size, MaxModelLen: &len128k})
	otherNull := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "custom", MinSizeBytes: size})
	if other.RequiredBytes != otherNull.RequiredBytes {
		t.Fatalf("non-vllm must ignore max_model_len: %d vs %d", other.RequiredBytes, otherNull.RequiredBytes)
	}
}

func TestScoreModelCatalogKVPerToken(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	len128k := int64(131072)
	size := int64(14 * gib) // Qwen 7B-class weights
	kvQwen7 := int64(57344) // 2 * 28 layers * 4 kv_heads * 128 head_dim * 2B

	// Exact: 14 GiB * 1.20 + 57344 * 131072 = 16.8 GiB + 7.0 GiB = 23.8 GiB.
	entry := verify.CatalogEntry{
		Alias: "Qwen/Qwen2.5-7B-Instruct", ServiceType: "vllm",
		MinSizeBytes: size, MaxModelLen: &len128k, KVCacheBytesPerToken: &kvQwen7,
	}
	wantRequired := int64(float64(size)*vllmContextRuntimeFactor) + kvQwen7*len128k

	mac := &Hardware{MemoryKind: MemoryUnified, UnifiedMemory: true, UsableBytes: 62 * gib}
	got := ScoreModel(mac, entry)
	if got.RequiredBytes != wantRequired {
		t.Fatalf("required=%d want=%d", got.RequiredBytes, wantRequired)
	}
	if got.Status == StatusTooLarge {
		t.Fatalf("7B with exact KV @128k on 62GiB should fit, got %s", got.Status)
	}

	// Catalog KV overrides the heuristic; both must scale with context but differ.
	heuristic := ScoreModel(mac, verify.CatalogEntry{
		Alias: "m", ServiceType: "vllm", MinSizeBytes: size, MaxModelLen: &len128k,
	})
	if heuristic.RequiredBytes == got.RequiredBytes {
		t.Fatalf("heuristic and exact KV should differ: both %d", got.RequiredBytes)
	}

	// 32B-class: 61 GiB weights + 32 GiB KV must be too_large on the Mac.
	kv32 := int64(262144)
	size32 := int64(61 * gib)
	got32 := ScoreModel(mac, verify.CatalogEntry{
		Alias: "Qwen/Qwen2.5-Coder-32B-Instruct", ServiceType: "vllm",
		MinSizeBytes: size32, MaxModelLen: &len128k, KVCacheBytesPerToken: &kv32,
	})
	if got32.Status != StatusTooLarge {
		t.Fatalf("32B @128k on 62GiB should be too_large, got %s required=%d", got32.Status, got32.RequiredBytes)
	}

	// Zero/negative KV values fall back to the heuristic.
	kvZero := int64(0)
	fallback := ScoreModel(mac, verify.CatalogEntry{
		Alias: "m", ServiceType: "vllm", MinSizeBytes: size, MaxModelLen: &len128k, KVCacheBytesPerToken: &kvZero,
	})
	if fallback.RequiredBytes != heuristic.RequiredBytes {
		t.Fatalf("kv=0 should fall back to heuristic: %d vs %d", fallback.RequiredBytes, heuristic.RequiredBytes)
	}

	// Non-vLLM ignores KV per token entirely.
	other := ScoreModel(mac, verify.CatalogEntry{
		Alias: "m", ServiceType: "custom", MinSizeBytes: size, MaxModelLen: &len128k, KVCacheBytesPerToken: &kvQwen7,
	})
	otherNull := ScoreModel(mac, verify.CatalogEntry{Alias: "m", ServiceType: "custom", MinSizeBytes: size})
	if other.RequiredBytes != otherNull.RequiredBytes {
		t.Fatalf("non-vllm must ignore kv_cache_bytes_per_token: %d vs %d", other.RequiredBytes, otherNull.RequiredBytes)
	}
}

func TestScoreLlamaCppUsesContextFit(t *testing.T) {
	len8k := int64(8192)
	entry := verify.CatalogEntry{Alias: "m", ServiceType: "llama_cpp", MinSizeBytes: 4 << 30, MaxModelLen: &len8k}
	hw := &Hardware{MemoryKind: MemoryVRAM, UsableBytes: 24 << 30}
	got := ScoreModel(hw, entry)
	if got.Status == StatusUnknown || got.RequiredBytes <= entry.MinSizeBytes {
		t.Fatalf("llama_cpp should include context in the fit: %+v", got)
	}
	size := int64(4 << 30)
	plain := ScoreModel(hw, verify.CatalogEntry{Alias: "m", ServiceType: "llama_cpp", MinSizeBytes: size})
	if plain.RequiredBytes != int64(float64(size)*1.20) {
		t.Fatalf("llama_cpp overhead = %d", plain.RequiredBytes)
	}
}

func TestScoreEntriesForHostResolvesEngine(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	hw := &Hardware{MemoryKind: MemoryVRAM, UsableBytes: 22 * gib, SystemRAMBytes: 32 * gib}
	entries := []verify.CatalogEntry{
		{Alias: "dense/huge", ServiceType: "vllm", MinSizeBytes: 100 * gib},
		{Alias: "big/moe", ServiceType: "vllm", MinSizeBytes: 16 * gib, Engines: []string{"vllm", "llama_cpp"}},
	}
	win := scoreEntriesForHost(hw, entries, "", "windows")
	if win[0].Status != StatusTooLarge || win[1].Status != StatusTooLarge {
		t.Fatalf("both rows are too large for 22 GiB: %+v", win)
	}
	linux := scoreEntriesForHost(hw, entries, "", "linux")
	if linux[1].Status != StatusTooLarge {
		t.Fatalf("linux vllm row keeps the VRAM verdict: %+v", linux[1])
	}
}

func TestReportJSONStableShape(t *testing.T) {
	hw := &Hardware{
		OS: "darwin", Arch: "arm64", ProductName: "Apple M2",
		MemoryKind: MemoryUnified, UnifiedMemory: true,
		SystemRAMBytes: 16 << 30, UsableBytes: 10 << 30,
	}
	results := []ModelResult{
		{Alias: "a", ServiceType: "vllm", Status: StatusFits, MinSizeBytes: 1, RequiredBytes: 2},
		{Alias: "b", ServiceType: "vllm", Status: StatusTooLarge, MinSizeBytes: 9, RequiredBytes: 10},
	}
	report := BuildReport(hw, results, false)
	if len(report.Models) != 1 {
		t.Fatalf("expected too_large filtered out, got %d", len(report.Models))
	}
	if report.Summary.TooLarge != 1 || report.Summary.Total != 2 {
		t.Fatalf("summary=%+v", report.Summary)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"hardware", "models", "summary"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing key %s in %s", key, string(raw))
		}
	}
	body := strings.ToLower(string(raw))
	for _, secret := range []string{"expected_digest", "weight_fingerprint", "manifest", "sha256"} {
		if strings.Contains(body, secret) {
			t.Fatalf("JSON must not contain %s", secret)
		}
	}
}

func TestParseSystemProfilerGPU(t *testing.T) {
	// Exercise splitCSV used by Linux path.
	parts := splitCSV(`NVIDIA GeForce RTX 4090, 550.54.15, 24564, 1024, 23540, GPU-uuid`)
	if len(parts) < 5 {
		t.Fatalf("parts=%v", parts)
	}
	if parts[0] != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("name=%q", parts[0])
	}
}

func TestLoadOfflineCatalogFilters(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/catalog.json"
	payload := `{
	  "object":"list",
	  "data":[
	    {"alias":"a","service_type":"vllm","display_name":"A","min_size_bytes":100,"is_active":true},
	    {"alias":"b","service_type":"vllm","display_name":"B","min_size_bytes":200,"is_active":true,"engines":["vllm-metal"]},
	    {"alias":"c","service_type":"vllm","display_name":"C","min_size_bytes":300,"is_active":false},
	    {"alias":"d","service_type":"vllm","display_name":"D","min_size_bytes":200,"is_active":true,"engines":["vllm","vllm-metal","llama_cpp"]},
	    {"alias":"e","service_type":"llama_cpp","display_name":"E","min_size_bytes":200,"is_active":true,"engines":["llama_cpp"]}
	  ]
	}`
	if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadOfflineCatalog(path, "vllm")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries=%+v", entries)
	}

	all, err := LoadOfflineCatalog(path, "")
	if err != nil {
		t.Fatal(err)
	}
	win := filterEntriesForHost(all, "", "windows")
	if len(win) != 2 || win[0].Alias != "d" || win[1].Alias != "e" {
		t.Fatalf("windows host should keep llama_cpp-tagged rows, got %+v", win)
	}
	linux := filterEntriesForHost(all, "", "linux")
	if len(linux) != 3 || linux[2].Alias != "e" {
		t.Fatalf("linux should keep untagged vllm + tagged vllm + the llama_cpp row, got %+v", linux)
	}
	ft := filterEntriesForHost(all, "llama_cpp", "linux")
	if len(ft) != 2 || ft[0].Alias != "d" || ft[1].Alias != "e" {
		t.Fatalf("llama_cpp-tagged rows, got %+v", ft)
	}
	winVLLM := filterEntriesForHost(all, "vllm", "windows")
	if len(winVLLM) != 2 || winVLLM[0].Alias != "d" || winVLLM[1].Alias != "e" {
		t.Fatalf("windows --engine vllm should remap to llama_cpp and hide untagged, got %+v", winVLLM)
	}
	linuxVLLM := filterEntriesForHost(all, "vllm", "linux")
	if len(linuxVLLM) != 2 {
		t.Fatalf("linux --engine vllm should keep untagged+tagged, got %+v", linuxVLLM)
	}
	darwinVLLM := filterEntriesForHost(all, "vllm", "darwin")
	if len(darwinVLLM) != 3 {
		t.Fatalf("darwin --engine vllm should remap to vllm-metal (untagged implied), got %+v", darwinVLLM)
	}
}
