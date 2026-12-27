package setup

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/compat"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

// closedAddr is a loopback address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	return strings.TrimPrefix(stoppedEngine(t), "http://")
}

func masterArgs(t *testing.T, join string) []string {
	t.Helper()
	host, port, err := net.SplitHostPort(join)
	if err != nil {
		t.Fatal(err)
	}
	return []string{"serve", "org/m", "--nnodes", "2", "--node-rank", "0", "--master-addr", host, "--master-port", port}
}

// A Solo provider's commit is chosen right before a start, never for an
// engine that already serves.
func TestARunningSoloEngineKeepsItsCommit(t *testing.T) {
	cfg := vllmConfig(oldSHA)
	cfg.Provider.LLMURL = modelsServer(t, 0).URL
	called := false
	revision := func(context.Context, *config.Config) error { called = true; return nil }
	var out bytes.Buffer
	if err := ensureOnStartWith(t.Context(), cfg, Streams{In: strings.NewReader(""), Out: &out}, false, revision, nil, nil); err != nil {
		t.Fatal(err)
	}
	if called || !strings.Contains(out.String(), "is running at") {
		t.Errorf("chose a commit: %v\n%s", called, out.String())
	}
}

// A master whose join port is open waits for its workers; one that is not
// started yet does not.
func TestAMasterThatIsNotUpIsNotWaitingForWorkers(t *testing.T) {
	cfg := autoStartConfig(t)
	cfg.Provider.AutoStart = false
	cfg.Provider.EngineArgs = masterArgs(t, closedAddr(t))
	var out bytes.Buffer
	if err := ensureOnStart(t.Context(), cfg, Streams{In: strings.NewReader(""), Out: &out}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Waiting for workers") || !strings.Contains(out.String(), "Skipping") {
		t.Errorf("output %q, want the start skipped", out.String())
	}
}

// An engine that answers on its own port is starting, whatever its join port
// says.
func TestAMasterWhoseAPIIsComingUpIsNotWaitingForWorkers(t *testing.T) {
	cfg := vllmConfig("")
	cfg.Provider.LLMURL = modelsServer(t, 1).URL
	cfg.Provider.EngineArgs = masterArgs(t, strings.TrimPrefix(modelsServer(t, 0).URL, "http://"))
	var out bytes.Buffer
	if err := ensureOnStart(t.Context(), cfg, Streams{In: strings.NewReader(""), Out: &out}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Waiting for workers") || !strings.Contains(out.String(), "is already starting at") {
		t.Errorf("output %q, want an engine that is starting", out.String())
	}
}

// What the start says while it waits, and once the engine is up.
func TestTheStartSaysWhatItWaitsForAndWhatCameUp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		master, serve bool // a master's command; whether its HTTP API comes up
		waits, ends   string
	}{
		{"one machine", false, true, "Waiting for vLLM to start serving at ", "vLLM is ready at "},
		{"a master waiting for its workers", true, false, "Waiting for the master to accept other nodes at tcp://", "Waiting for workers to join ("},
		{"a master already serving", true, true, "Waiting for the master to accept other nodes at tcp://", "vLLM is ready at "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := autoStartConfig(t)
			join := closedAddr(t)
			if tc.master {
				cfg.Provider.EngineArgs = masterArgs(t, join)
			}
			// The last step before the start: the engine comes up here, so no
			// process is started.
			revision := func(context.Context, *config.Config) error {
				if tc.serve {
					serveAt(t, cfg.Provider.LLMURL)
				} else {
					serveAt(t, "http://"+join)
				}
				return nil
			}
			var out bytes.Buffer
			if err := ensureOnStartWith(t.Context(), cfg, Streams{In: strings.NewReader(""), Out: &out}, false, revision, nil, nil); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.waits, tc.ends} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output does not say %q:\n%s", want, out.String())
				}
			}
			if tc.ends != "Waiting for workers to join (" && strings.Contains(out.String(), "Waiting for workers") {
				t.Errorf("a serving engine is said to wait for workers:\n%s", out.String())
			}
		})
	}
}

// What the start prints about the commit goes where the rest of it goes.
func TestTheStartReportsTheCatalogOnItsOwnOutput(t *testing.T) {
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	cfg := autoStartConfig(t)
	platform := httptest.NewServer(nil)
	platform.Close()
	cfg.Provider.URL = platform.URL
	var out bytes.Buffer
	_, _ = EnsureOnStartAt(t.Context(), cfg, "", Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if !strings.Contains(out.String(), "Could not read the model catalog") {
		t.Errorf("output does not say the catalog could not be read:\n%s", out.String())
	}
}

func TestOneOrphanIsReportedInTheSingular(t *testing.T) {
	want := "1 vLLM engine process with no API server is holding memory (" + macminiOrphan.Summary() + "); stop it with: kill 41467"
	if got := orphanHint([]engine.Orphan{macminiOrphan}); got != want {
		t.Errorf("hint %q, want %q", got, want)
	}
}

// Memory too low for any share is no share, not a share of nothing.
func TestTooLittleFreeMemoryLeavesTheShareUnset(t *testing.T) {
	hw := gb10()
	hw.MemoryFreeBytes = 1 << 30
	if got := shareChoiceFor(engine.KindVLLM, serveArgs, hw); got != (ShareChoice{}) {
		t.Errorf("shareChoiceFor = %+v, want none", got)
	}
}

func TestTheFlockCommandAddsAndReportsOnlyAShareItChose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		choice ShareChoice
		added  bool
	}{
		{"chosen now", ShareChoice{Share: 0.7, TotalBytes: peipeiTotal, FreeBytes: peipeiFree}, true},
		{"none", ShareChoice{}, false},
		{"the operator's own", ShareChoice{Share: 0.7, FromCommand: true}, false},
	} {
		useShare(t, tc.choice)
		var out strings.Builder
		spec := flockCommand(t.Context(), &out, soloVLLM(), engine.KindVLLM, engine.Spec{Args: serveArgs})
		if added := !slices.Equal(spec.Args, serveArgs); added != tc.added || (out.Len() != 0) != tc.added {
			t.Errorf("%s: args %v, output %q; want a share added and reported: %v", tc.name, spec.Args, out.String(), tc.added)
		}
	}
}

// A start is refused only on a listed model and a clean hardware reading.
func TestADoubtfulFitIsNotARefusal(t *testing.T) {
	small := gpuWithFree(fitGiB)
	for name, d := range map[string]startFitDeps{
		"an entry that is not listed": {
			catalog: func(context.Context, *config.Config) (verify.CatalogEntry, bool, error) { return fitEntry, false, nil },
			detect:  func(context.Context) (*compat.Hardware, error) { return small, nil },
		},
		"a reading that failed": {
			catalog: func(context.Context, *config.Config) (verify.CatalogEntry, bool, error) { return fitEntry, true, nil },
			detect:  func(context.Context) (*compat.Hardware, error) { return small, errors.New("nvidia-smi: exit status 9") },
		},
	} {
		if err := startFitWith(t.Context(), fitConfig(), nil, d); err != nil {
			t.Errorf("%s: %v, want the start to go on", name, err)
		}
	}
}

func TestACommandEndingInTheSplitFlagHasNoNote(t *testing.T) {
	if note := tensorParallelNote(engine.Spec{Args: []string{"serve", "--tensor-parallel-size"}}); note != "" {
		t.Errorf("note %q, want none", note)
	}
}
