//go:build windows

package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
