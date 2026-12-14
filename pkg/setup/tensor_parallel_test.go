package setup

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// Rented trusted provider plan, item TW0. Unasked, vLLM loads a model onto one
// GPU, so a machine with two H200s could not serve a 70B. When the client
// builds the vLLM (CUDA) command itself on a machine with more than one
// dedicated GPU, it splits the model across all of them with
// --tensor-parallel-size. A saved command (a flock's, built by the server),
// vLLM Metal, llama.cpp and a single GPU are left as they are.

func useGPUs(t *testing.T, n int) {
	t.Helper()
	old := countGPUs
	t.Cleanup(func() { countGPUs = old })
	countGPUs = func(context.Context) int { return n }
}

func TestTwoGPUsSplitTheModelAcrossBoth(t *testing.T) {
	spec := withTensorParallel(engine.Spec{Args: serveArgs}, engine.KindVLLM, soloVLLM(), 2)
	if !strings.HasSuffix(strings.Join(spec.Args, " "), "--tensor-parallel-size 2") {
		t.Errorf("args %v, want --tensor-parallel-size 2", spec.Args)
	}
}

// Negative: one GPU, no GPU, another engine or a saved command get no flag.
func TestTensorParallelIsLeftOutWhenItShould(t *testing.T) {
	flock := soloVLLM()
	flock.Provider.EngineArgs = []string{"serve", "org/m", "--nnodes", "2"}
	cases := []struct {
		name string
		kind engine.Kind
		cfg  *config.Config
		gpus int
	}{
		{"one GPU", engine.KindVLLM, soloVLLM(), 1},
		{"no GPU", engine.KindVLLM, soloVLLM(), 0},
		{"vLLM Metal", engine.KindVLLMMetal, soloVLLM(), 2},
		{"llama.cpp", engine.KindLlamaCpp, soloVLLM(), 2},
		{"a flock's saved command", engine.KindVLLM, flock, 2},
	}
	for _, c := range cases {
		spec := withTensorParallel(engine.Spec{Args: serveArgs}, c.kind, c.cfg, c.gpus)
		if !slices.Equal(spec.Args, serveArgs) {
			t.Errorf("%s: args %v, want %v", c.name, spec.Args, serveArgs)
		}
	}
}

func TestTheWizardStartsVLLMOnEveryGPU(t *testing.T) {
	useGPUs(t, 2)
	var started engine.Spec
	captureStart(t, &started)
	var out strings.Builder
	_ = maybeStart(engine.KindVLLM, vllmSpec, startConfig(t), Options{Yes: true}, true, Streams{Out: &out, Err: &out}, nil)
	if !strings.Contains(strings.Join(started.Args, " "), "--tensor-parallel-size 2") {
		t.Errorf("started %v, want --tensor-parallel-size 2", started.Args)
	}
	if slices.Contains(vllmSpec.Args, "--tensor-parallel-size") {
		t.Errorf("the shared spec was modified: %v", vllmSpec.Args)
	}
}
