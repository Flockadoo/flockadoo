package winglink

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"time"
)

// Leave tells the server this worker leaves its flock. The server marks the
// node left and expires its Winglink node.
func Leave(ctx context.Context, base, token string) error {
	return doJSON(ctx, base, http.MethodPost, "/api/provider/network/node/leave", token, nil, nil)
}

// Stop logs this machine out of Winglink and stops winglinkd. A machine
// without Winglink has nothing to stop.
func Stop(ctx context.Context) error {
	cli, err := trustedCLI()
	if err != nil {
		return nil //nolint:nilerr // no root-owned winglink installed: nothing to stop
	}
	manual := fmt.Sprintf("stop it with: sudo %s logout; sudo pkill -x winglinkd", cli)
	if err := ensureSudo(ctx, "stop winglink"); err != nil {
		return fmt.Errorf("%w; %s", err, manual)
	}
	clearAuthKey()
	// A daemon that is already down cannot log out; stopping it still runs.
	if logout, err := commandAsRoot(ctx, cli, "logout"); err == nil {
		_ = logout.Run()
	}
	// By process name: a command-line match would also hit the sudo running pkill.
	// pkill's exit status cannot tell "none running" from a sudo refusal, so look afterwards.
	bin, argv := rootArgv(euid(), "pkill", "-x", "winglinkd")
	_ = exec.CommandContext(ctx, bin, argv...).Run() //nolint:gosec // G204: bin is pkill or sudo with fixed arguments
	// winglinkd tidies its routes on SIGTERM before it exits.
	deadline := time.Now().Add(5 * time.Second)
	for {
		gone, err := daemonGone(exec.CommandContext(ctx, "pgrep", "-x", "winglinkd").Run())
		if err != nil {
			return fmt.Errorf("%w; %s", err, manual)
		}
		if gone {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("winglinkd is still running; %s", manual)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// daemonGone reads pgrep's result: exit 1 means no winglinkd. Any other
// failure (pgrep missing, say) cannot tell.
func daemonGone(pgrepErr error) (bool, error) {
	var exit *exec.ExitError
	if pgrepErr == nil {
		return false, nil
	}
	if errors.As(pgrepErr, &exit) && exit.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("checking for winglinkd: %w", pgrepErr)
}
