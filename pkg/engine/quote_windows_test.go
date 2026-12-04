//go:build windows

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

// A quoted value reaches PowerShell as itself, with nothing inside it run.
func TestPowerShellRunsNothingInsideAQuotedValue(t *testing.T) {
	// PowerShell writes a startup profile under the user's folders; give it its
	// own, so nothing lands in HOME.
	home := t.TempDir()
	env := append(os.Environ(), "HOME="+home, "USERPROFILE="+home,
		"APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"))
	for _, v := range []string{
		"$(throw 'ran')", "a;throw 'ran'", "it's", "x ‘y’ ‚z‛", `say "$env:PATH"`, "two words", "a&b|c",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		script := "[Console]::OutputEncoding = [Text.Encoding]::UTF8; [Console]::Out.Write(" + quote(v) + ")"
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil || string(out) != v {
			t.Errorf("%q: PowerShell saw %q (%v)", v, out, err)
		}
	}
}

// Setup tells the operator to paste the serve command into PowerShell. A flock
// command carries HF_HUB_OFFLINE=1, and a value can hold = or $(...). PowerShell
// does not take NAME=value as an assignment: the name would be the command, an
// unquoted = is an operator, and an unquoted $(...) runs.
func TestThePrintedCommandIsAPowerShellScript(t *testing.T) {
	got := Spec{
		Bin:  "vllm",
		Args: []string{"serve", "org/model"},
		Env:  []string{"HF_HUB_OFFLINE=1", "TOKEN=abc=", "FLOCKADOO_A=$(throw 'ran')", "FLOCKADOO_B=it's"},
	}.Display()
	want := "$env:HF_HUB_OFFLINE='1'; $env:TOKEN='abc='; $env:FLOCKADOO_A='$(throw ''ran'')'; $env:FLOCKADOO_B='it''s'; vllm serve org/model"
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}

	home := t.TempDir()
	env := append(os.Environ(), "HOME="+home, "USERPROFILE="+home,
		"APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The assignments are the printed ones. cmd prints ok only if PowerShell
	// accepted the line and did not run the $(throw) inside a value.
	run := Spec{
		Bin:  "cmd.exe",
		Args: []string{"/c", "echo", "ok"},
		Env:  []string{"HF_HUB_OFFLINE=1", "TOKEN=abc=", "FLOCKADOO_A=$(throw 'ran')"},
	}.Display()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", run)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("pasting %s: %v\n%s", run, err, out)
	}
}
