package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The engine log is only appended to, so a large one is put aside at a start.
// The log is rotated before the engine is run, so the engine need not exist:
// Windows would not run the stand-in this test first used.
func TestALargeEngineLogIsRotatedAtStart(t *testing.T) {
	for size, rotated := range map[int64]bool{1 << 10: false, 50 << 20: false, 50<<20 + 1: true} {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "engine.log")
		if err := os.WriteFile(logPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(logPath, size); err != nil {
			t.Fatal(err)
		}
		if _, err := StartDetached(Spec{Bin: filepath.Join(dir, "no-such-engine")}, logPath); err == nil {
			t.Fatal("an engine that does not exist started")
		}
		_, err := os.Stat(logPath + ".1")
		if (err == nil) != rotated {
			t.Errorf("%d bytes: rotated = %v, want %v", size, err == nil, rotated)
		}
	}
}

// The size taken before a start is of the old log; a rotated log is read whole.
func TestARefusalIsExplainedAfterTheLogWasRotated(t *testing.T) {
	log := filepath.Join(t.TempDir(), "engine.log")
	if err := os.WriteFile(log, []byte(kvCacheRefusal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ExplainStartFailure(errors.New("engine exited"), log, 60<<20)
	if !errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("ExplainStartFailure = %v, want the refusal", got)
	}
}
