package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	if dir := venvBin(spec.Bin); dir != "" {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = pathFirst(cmd.Env, dir)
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

// venvBin is the directory of an engine run from a virtual environment (an
// absolute path whose directory's parent holds pyvenv.cfg, as ~/.venv-vllm's
// does), or "". The engine is run by its full path, not activated, so the tools
// installed beside it (vLLM 0.35 on two GPUs runs ninja) are on its PATH only
// if the client puts them there.
func venvBin(bin string) string {
	if !filepath.IsAbs(bin) {
		return ""
	}
	dir := filepath.Dir(bin)
	if !fileExists(filepath.Join(filepath.Dir(dir), "pyvenv.cfg")) {
		return ""
	}
	return dir
}

// pathFirst is env with dir first on its PATH, as activating the venv would
// put it: the entry is changed in place whatever its case (Windows spells it
// Path), and added when env has none. os/exec keeps the last of a repeated key
// (a PATH in engine_env comes after the client's own), so the last is changed.
func pathFirst(env []string, dir string) []string {
	out := slices.Clone(env)
	for i := len(out) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(out[i], "="); ok && strings.EqualFold(k, "PATH") {
			out[i] = k + "=" + dir + string(os.PathListSeparator) + v
			return out
		}
	}
	return append(out, "PATH="+dir)
}
