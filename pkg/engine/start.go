package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	// DefaultStartTimeout is how long StartAndWait waits when weights should already be local.
	DefaultStartTimeout = 10 * time.Minute
	// DefaultDownloadTimeout is how long setup waits for first-run HuggingFace fetch + load.
	DefaultDownloadTimeout = 2 * time.Hour
	// maxEngineLog is the engine log size above which a start rotates it.
	maxEngineLog = 50 << 20
)

// LogPath is where detached engine stdout/stderr go.
func LogPath(logDir string) string {
	if logDir == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			logDir = filepath.Join(home, ".local", "state", "flockadoo", "log")
		}
	}
	return filepath.Join(logDir, "engine.log")
}

// StartDetached launches spec so it survives flockadoo exit.
// The returned channel receives the process exit error (or nil) once.
func StartDetached(spec Spec, logPath string) (<-chan error, error) {
	if spec.Bin == "" {
		return nil, fmt.Errorf("engine binary is empty")
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, fmt.Errorf("create engine log directory: %w", err)
	}
	// The engine only appends, so a large log is put aside here, keeping one.
	// A failure (Windows, a log still held open) leaves it where it is.
	if info, err := os.Stat(logPath); err == nil && info.Size() > maxEngineLog {
		_ = os.Rename(logPath, logPath+".1")
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open engine log: %w", err)
	}
	cmd := exec.Command(spec.Bin, spec.Args...) //nolint:forbidigo,gosec,noctx // the engine must survive the client's exit, so no context may kill it; spec is the saved or server-built serve command
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		extra := ""
		if fileExists(spec.Bin) && !runnableBin(spec.Bin) {
			extra = " (" + brokenBinReason(spec.Bin) + ")"
		}
		return nil, fmt.Errorf("start %s: %w%s", spec.CommandLine(), err, extra)
	}
	_ = logFile.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return exited, nil
}
