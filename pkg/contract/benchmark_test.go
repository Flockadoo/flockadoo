package contract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/benchmark"
	"github.com/Flockadoo/flockadoo/pkg/health"
)

// A client that has measured its concurrency reports it with its health:
// health.benchmark.request.json is health.request.json with that report,
// copied into flockadoo-server's tests/contract/testdata/client/<version>/ on
// the next client release. The existing health.request.json (nothing
// measured) is unchanged.
func TestAReportCarriesTheBenchmark(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var report health.HealthReport
	if err := json.Unmarshal(read("health.request.json"), &report); err != nil {
		t.Fatal(err)
	}
	report.Benchmark = &health.BenchmarkSummary{
		Concurrency: 8,
		MeasuredAt:  time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC),
		Levels: []benchmark.LevelResult{
			{N: 8, P95TTFT: 850 * time.Millisecond, MinDecodeTPS: 21.5, AggregateTPS: 172.4},
			{N: 16, Errors: 1, Preemptions: 2, P95TTFT: 4200 * time.Millisecond, MinDecodeTPS: 9.5, AggregateTPS: 180.25},
		},
	}
	got, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if want := read("health.benchmark.request.json"); !jsonEqual(got, want) {
		t.Fatalf("the client's benchmark report drifted from health.benchmark.request.json\ngot  %s\nwant %s", got, want)
	}
}
