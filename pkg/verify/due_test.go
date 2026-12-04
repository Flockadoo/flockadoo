package verify

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An answer belongs to one set of files. When they change, or arrive, the
// model is asked about at the next refresher tick, not when the answer ages.
func TestChangedFilesAreDueAtOnce(t *testing.T) {
	w := newWorld(t, "m")
	w.v.SetTiming(time.Hour, time.Hour)
	w.nodeSays("verified")
	w.v.Refresh(context.Background(), "m")
	if w.v.due("m") {
		t.Fatal("due right after an answer for unchanged files")
	}
	if err := os.WriteFile(filepath.Join(w.dir, "config.json"), []byte(`{"model_type":"changed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !w.v.due("m") {
		t.Fatal("not due although the files changed")
	}
}

func TestFilesThatArriveLateAreDueAtOnce(t *testing.T) {
	w := newWorld(t, "m")
	w.v.SetTiming(time.Hour, time.Hour)
	w.nodeSays("verified")
	weights := filepath.Join(w.dir, "model.safetensors")
	raw, err := os.ReadFile(weights)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(weights); err != nil {
		t.Fatal(err)
	}
	w.v.Refresh(context.Background(), "m")
	if w.v.due("m") {
		t.Fatal("due again while the weights are still absent")
	}
	if err := os.WriteFile(weights, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !w.v.due("m") {
		t.Fatal("not due although the weights arrived")
	}
}
