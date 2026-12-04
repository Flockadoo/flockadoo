package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The engine log is only appended to, so a large one is put aside at a start.
func TestALargeEngineLogIsRotatedAtStart(t *testing.T) {
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true command to stand in for an engine") //nolint:forbidigo // platform-specific: Windows has no true
	}
	for size, rotated := range map[int64]bool{1 << 10: false, 60 << 20: true} {
		logPath := filepath.Join(t.TempDir(), "engine.log")
		if err := os.WriteFile(logPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(logPath, size); err != nil {
			t.Fatal(err)
		}
		exited, err := StartDetached(Spec{Bin: bin}, logPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := <-exited; err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(logPath + ".1")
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
