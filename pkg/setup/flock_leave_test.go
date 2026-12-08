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
	cfg.Provider.LLMURL = "http://100.64.0.2:8000"
	cfg.Provider.HFRevision = "0123456789abcdef0123456789abcdef01234567"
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
	// The flock wrote these: the engine on its Winglink address and the master's pinned commit.
	if p.Provider.LLMURL != "http://127.0.0.1:8000" || p.Provider.HFRevision != "" {
		t.Fatalf("flock engine settings kept: llm_url=%q hf_revision=%q", p.Provider.LLMURL, p.Provider.HFRevision)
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
	if strings.Contains(err.Error(), "node-tok") || strings.Contains(err.Error(), "join-abc") {
		t.Fatalf("error shows a credential (I12): %v", err)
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

// A provider key (not a join code) is the owner's own and stays.
func TestFlockLeaveKeepsProviderKey(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	cfg := workerConfig()
	cfg.Provider.APIKey = "sk-mine"
	if err := runFlock(context.Background(), []string{"leave"}, leaveDeps(cfg, rec, nil, &out)); err != nil {
		t.Fatal(err)
	}
	if rec.saved.Provider.APIKey != "sk-mine" {
		t.Fatalf("API key = %q", rec.saved.Provider.APIKey)
	}
}

// The server has let go but the config could not be written: say so, and
// leave Winglink alone so the machine matches what the config still says.
func TestFlockLeaveSaveFails(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	d := leaveDeps(workerConfig(), rec, nil, &out)
	d.Save = func(*config.Config) error { return errors.New("disk full") }
	if err := runFlock(context.Background(), []string{"leave"}, d); err == nil {
		t.Fatal("leave = nil when the config was not saved")
	}
	if rec.stopped {
		t.Fatal("Winglink stopped although the config was not saved")
	}
}

// The machine has left; only Winglink failed to stop. Leave succeeds and
// says what to run by hand.
func TestFlockLeaveWinglinkStopFails(t *testing.T) {
	rec := &leaveRecorder{}
	var out bytes.Buffer
	d := leaveDeps(workerConfig(), rec, nil, &out)
	d.StopWinglink = func(context.Context) error {
		return errors.New("winglinkd is still running; stop it with: sudo pkill -f /x/winglinkd")
	}
	if err := runFlock(context.Background(), []string{"leave"}, d); err != nil {
		t.Fatal(err)
	}
	if rec.saved == nil {
		t.Fatal("config not saved")
	}
	if !strings.Contains(out.String(), "sudo pkill -f /x/winglinkd") {
		t.Fatalf("output does not pass on how to stop Winglink:\n%s", out.String())
	}
}

// The usage shows --config after leave; it must work before it too.
func TestFlockArgsConfigEitherSide(t *testing.T) {
	for _, args := range [][]string{
		{"leave", "--config", "/x/config.yaml"},
		{"--config", "/x/config.yaml", "leave"},
	} {
		path, command, err := flockArgs(args, &bytes.Buffer{})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if path != "/x/config.yaml" || len(command) != 1 || command[0] != "leave" {
			t.Fatalf("%v: path=%q command=%v", args, path, command)
		}
	}
}
