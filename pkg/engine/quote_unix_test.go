//go:build !windows

package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Setup prints the engine command, built from the platform's strings, for the
// operator to paste. Pasting it must pass each string through and run nothing
// inside it.
func TestThePrintedCommandRunsNothingInsideItsValues(t *testing.T) {
	dir := t.TempDir()
	hostile := []string{
		"$(touch " + dir + "/a)", "`touch " + dir + "/b`", "x;touch " + dir + "/c",
		`say "$(touch ` + dir + `/d)"`, "a|b&c>e<f", "it's", `back\slash`, "$HOME", "*", "~", "#x",
		"two words", "line\nbreak", "{\"rope_type\":\"yarn\"}", "",
		"org/model-7B", "--max-model-len=8192",
	}
	script := Spec{
		Bin:  "printf",
		Args: append([]string{`%s\0`}, hostile...),
		Env:  []string{"FLOCKADOO_A=$(touch " + dir + "/env)", "FLOCKADOO_B=plain"},
	}.Display()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v running %s", err, script)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if strings.Join(got, "|") != strings.Join(hostile, "|") {
		t.Errorf("the shell saw %q, want %q", got, hostile)
	}
	if ran, _ := os.ReadDir(filepath.Clean(dir)); len(ran) != 0 {
		t.Errorf("pasting ran commands: %v", ran)
	}
}

// An ordinary command reads as before.
func TestAnOrdinaryCommandIsNotQuoted(t *testing.T) {
	s := Spec{Bin: "/home/u/.venv-vllm/bin/vllm", Args: []string{"serve", "Qwen/Qwen2.5-7B-Instruct", "--port", "8000"}, Env: []string{"HF_HUB_OFFLINE=1"}}
	want := "HF_HUB_OFFLINE=1 /home/u/.venv-vllm/bin/vllm serve Qwen/Qwen2.5-7B-Instruct --port 8000"
	if got := s.Display(); got != want {
		t.Errorf("got %s", got)
	}
}

// An environment entry that is not NAME=value is quoted whole, so the shell
// does not read part of it as an assignment.
func TestAnOddEnvironmentEntryIsQuotedWhole(t *testing.T) {
	for entry, want := range map[string]string{
		"NAME=two words":     "NAME='two words' vllm",
		"BAD-NAME=two words": "'BAD-NAME=two words' vllm",
		"NOVALUE":            "NOVALUE vllm",
	} {
		if got := (Spec{Bin: "vllm", Env: []string{entry}}).Display(); got != want {
			t.Errorf("%q displays as %s, want %s", entry, got, want)
		}
	}
}
