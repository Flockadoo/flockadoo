//go:build windows

package engine

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// A quoted value reaches PowerShell as itself, with nothing inside it run.
func TestPowerShellRunsNothingInsideAQuotedValue(t *testing.T) {
	for _, v := range []string{
		"$(throw 'ran')", "a;throw 'ran'", "it's", "x ‘y’ ‚z‛", `say "$env:PATH"`, "two words", "a&b|c",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		script := "[Console]::OutputEncoding = [Text.Encoding]::UTF8; [Console]::Out.Write(" + quote(v) + ")"
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput() //nolint:gosec // G204: the test's own hostile values are what is under test
		cancel()
		if err != nil || string(out) != v {
			t.Errorf("%q: PowerShell saw %q (%v)", v, out, err)
		}
	}
}
