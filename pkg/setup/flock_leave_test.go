package setup

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
)

type leaveRecorder struct {
	token   string
	left    bool
	stopped bool
	saved   *config.Config
}

func workerConfig() *config.Config {
	cfg := config.Defaults()
	cfg.Provider.URL = "https://api.example"
	cfg.Provider.APIKey = "join-abc"
	cfg.Provider.FlockRole = "worker"
	cfg.Provider.NodeToken = "node-tok"
	cfg.Provider.EngineArgs = []string{"--headless"}
	cfg.Provider.EngineEnv = []string{"VLLM_HOST_IP=100.64.0.2"}
	return cfg
}

func leaveDeps(cfg *config.Config, rec *leaveRecorder, leaveErr error, out *bytes.Buffer) flockDeps {
	return flockDeps{
		Config: cfg,
		Leave: func(_ context.Context, base, token string) error {
			rec.left, rec.token = true, token
			return leaveErr
		},
		StopWinglink: func(context.Context) error { rec.stopped = true; return nil },
		Save:         func(c *config.Config) error { rec.saved = c; return nil },
		Out:          out,
	}
}

func TestFlockLeaveTellsServerClearsConfigStopsWinglink(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	if err := runFlock(context.Background(), []string{"leave"}, leaveDeps(workerConfig(), rec, nil, &out)); err != nil {
		t.Fatal(err)
	}
	if !rec.left || rec.token != "node-tok" {
		t.Fatalf("server leave: called=%v token=%q", rec.left, rec.token)
	}
	p := rec.saved
	if p == nil {
		t.Fatal("config not saved")
	}
	if p.Provider.FlockRole != "" || p.Provider.NodeToken != "" || p.Provider.EngineArgs != nil || p.Provider.EngineEnv != nil {
		t.Fatalf("flock settings kept: role=%q token=%q args=%v env=%v",
			p.Provider.FlockRole, p.Provider.NodeToken, p.Provider.EngineArgs, p.Provider.EngineEnv)
	}
	if p.Provider.APIKey != "" {
		t.Fatalf("spent join code kept as the API key: %q", p.Provider.APIKey)
	}
	if !rec.stopped {
		t.Fatal("Winglink not stopped")
	}
	if !strings.Contains(out.String(), "flockadoo setup") {
		t.Fatalf("output does not say how to serve alone:\n%s", out.String())
	}
	if strings.Contains(out.String(), "node-tok") {
		t.Fatal("output shows the node token (I12)")
	}
}

// A server that cannot be reached must leave the machine as it was, so the
// command can be run again (negative case).
func TestFlockLeaveServerErrorChangesNothing(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	cfg := workerConfig()
	err := runFlock(context.Background(), []string{"leave"}, leaveDeps(cfg, rec, errors.New("connection refused"), &out))
	if err == nil {
		t.Fatal("leave succeeded with the server down")
	}
	if rec.saved != nil || rec.stopped {
		t.Fatalf("changed the machine anyway: saved=%v stopped=%v", rec.saved != nil, rec.stopped)
	}
	if cfg.Provider.NodeToken != "node-tok" || cfg.Provider.FlockRole != "worker" {
		t.Fatal("config changed in memory")
	}
}

// The owner already removed this machine: the server rejects the token, and
// leaving still cleans up this machine.
func TestFlockLeaveAfterOwnerRemoved(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	err := runFlock(context.Background(), []string{"leave"},
		leaveDeps(workerConfig(), rec, errors.New("POST /api/provider/network/node/leave: invalid node token"), &out))
	if err != nil {
		t.Fatal(err)
	}
	if rec.saved == nil || rec.saved.Provider.NodeToken != "" || !rec.stopped {
		t.Fatalf("not cleaned up: saved=%v stopped=%v", rec.saved != nil, rec.stopped)
	}
}

func TestFlockLeaveRefusesMaster(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	cfg := config.Defaults()
	cfg.Provider.APIKey = "sk-owner"
	cfg.Provider.FlockRole = "master"
	err := runFlock(context.Background(), []string{"leave"}, leaveDeps(cfg, rec, nil, &out))
	if err == nil || !strings.Contains(err.Error(), "master") {
		t.Fatalf("err = %v, want a master refusal", err)
	}
	if rec.left || rec.saved != nil || rec.stopped {
		t.Fatal("a master was taken out of its flock")
	}
}

func TestFlockLeaveNotInFlock(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	cfg := config.Defaults()
	cfg.Provider.APIKey = "sk-solo"
	err := runFlock(context.Background(), []string{"leave"}, leaveDeps(cfg, rec, nil, &out))
	if err == nil || !strings.Contains(err.Error(), "not in a flock") {
		t.Fatalf("err = %v", err)
	}
	if rec.left || rec.saved != nil || rec.stopped {
		t.Fatal("changed a machine that is not in a flock")
	}
}

func TestFlockUnknownCommand(t *testing.T) {
	var out bytes.Buffer
	err := runFlock(context.Background(), []string{"quit"}, leaveDeps(workerConfig(), &leaveRecorder{}, nil, &out))
	if err == nil || !strings.Contains(err.Error(), "leave") {
		t.Fatalf("err = %v", err)
	}
}
