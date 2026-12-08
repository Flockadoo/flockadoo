package setup

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/winglink"
)

const flockUsage = `Usage:
  flockadoo flock leave [--config path]

Commands:
  leave   Take this machine out of the Team Flock it joined as a worker. Tells
          Flockadoo, removes the flock settings from the config and stops
          Winglink (asks for sudo). Stop the client first.
`

// RunFlock runs `flockadoo flock` with the client's config file.
func RunFlock(ctx context.Context, args []string, s Streams) error {
	path, command, err := flockArgs(args, s.Err)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return err
		}
		path = p
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	return runFlock(ctx, command, flockDeps{
		Config:       cfg,
		Leave:        winglink.Leave,
		StopWinglink: winglink.Stop,
		Save:         func(cfg *config.Config) error { return config.Save(path, cfg) },
		Out:          s.Out,
	})
}

// flockArgs returns --config and the command words.
func flockArgs(args []string, errOut io.Writer) (configPath string, command []string, err error) {
	fs := flag.NewFlagSet("flock", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&configPath, "config", "", "Path to configuration file")
	fs.Usage = func() { _, _ = fmt.Fprint(errOut, flockUsage) }
	command, err = parseInterleaved(fs, args)
	if err != nil {
		return "", nil, err
	}
	return configPath, command, nil
}

// flockDeps is what `flockadoo flock` needs. Tests replace each part.
type flockDeps struct {
	Config       *config.Config
	Leave        func(ctx context.Context, base, token string) error
	StopWinglink func(ctx context.Context) error
	Save         func(*config.Config) error
	Out          io.Writer
}

func runFlock(ctx context.Context, args []string, d flockDeps) error {
	if len(args) != 1 || args[0] != "leave" {
		return errors.New("the only command is leave (flockadoo flock leave)")
	}
	cfg := d.Config
	if cfg.Provider.FlockRole == "master" {
		return errors.New("this machine is the flock's master; to stop the flock, delete it on its Settings page in the dashboard")
	}
	if !cfg.EnrolledWorker() {
		return errors.New("this machine is not in a flock")
	}
	// The server first: if it cannot be told, nothing changes and leave can run again.
	if err := d.Leave(ctx, cfg.Provider.URL, cfg.Provider.NodeToken); err != nil && !NodeRemoved(err) {
		return fmt.Errorf("telling Flockadoo this machine leaves: %w", err)
	}
	cfg.Provider.FlockRole = ""
	cfg.Provider.NodeToken = ""
	cfg.Provider.EngineArgs, cfg.Provider.EngineEnv = nil, nil
	// The flock pointed the engine at this machine's Winglink address and pinned the master's commit.
	cfg.Provider.LLMURL = engine.DefaultURL(engine.Kind(cfg.Provider.Engine))
	cfg.Provider.HFRevision = ""
	if strings.HasPrefix(credential(cfg.Provider.APIKey), "join-") {
		cfg.Provider.APIKey = ""
	}
	if err := d.Save(cfg); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(d.Out, "This machine has left the flock.")
	if err := d.StopWinglink(ctx); err != nil {
		_, _ = fmt.Fprintf(d.Out, "Winglink did not stop: %v\n", err)
	}
	_, _ = fmt.Fprintln(d.Out, "If the flock's vLLM is still running here, stop it: pkill -f 'vllm serve'")
	_, _ = fmt.Fprintln(d.Out, "To serve on your own, run: flockadoo setup --api-key <your provider API key>")
	return nil
}
