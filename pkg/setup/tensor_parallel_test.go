package setup

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// Rented trusted provider plan, item TW0. Unasked, vLLM loads a model onto one
// GPU, so a machine with two H200s could not serve a 70B. When the client
// starts vLLM (CUDA) itself on a machine with more than one dedicated GPU of
// the same kind, it splits the model across them with --tensor-parallel-size:
// the largest power of two up to 4 (vLLM refuses a size that does not divide
// the model's attention heads; 28 of Qwen2.5-7B do not divide by 8). A Solo
// provider's saved command gets it too. A flock's command (--nnodes), a
// command that sets the size itself or pins its GPUs (CUDA_VISIBLE_DEVICES),
// vLLM Metal, llama.cpp and a single GPU are left as they are.

func useGPUs(t *testing.T, n int) {
	t.Helper()
	old := countGPUs
	t.Cleanup(func() { countGPUs = old })
	countGPUs = func(context.Context) int { return n }
}

func TestTheModelIsSplitAcrossAPowerOfTwoGPUs(t *testing.T) {
	for gpus, want := range map[int]string{2: "2", 3: "2", 4: "4", 6: "4", 8: "4"} {
		spec := withTensorParallel(engine.Spec{Args: serveArgs}, engine.KindVLLM, gpus)
		if !strings.HasSuffix(strings.Join(spec.Args, " "), "--tensor-parallel-size "+want) {
			t.Errorf("%d GPUs: args %v, want --tensor-parallel-size %s", gpus, spec.Args, want)
		}
	}
}

// Negative: one GPU, no GPU, another engine, a flock's command, a size or GPUs
// the command sets itself get no flag.
func TestTensorParallelIsLeftOutWhenItShould(t *testing.T) {
	flock := append(slices.Clone(serveArgs), "--nnodes", "2", "--node-rank", "0")
	own := append(slices.Clone(serveArgs), "--tensor-parallel-size", "1")
	ownEq := append(slices.Clone(serveArgs), "--tensor-parallel-size=1")
	ownTP := append(slices.Clone(serveArgs), "-tp", "1")
	cases := []struct {
		name string
		kind engine.Kind
		spec engine.Spec
		gpus int
	}{
		{"one GPU", engine.KindVLLM, engine.Spec{Args: serveArgs}, 1},
		{"no GPU", engine.KindVLLM, engine.Spec{Args: serveArgs}, 0},
		{"vLLM Metal", engine.KindVLLMMetal, engine.Spec{Args: serveArgs}, 2},
		{"llama.cpp", engine.KindLlamaCpp, engine.Spec{Args: serveArgs}, 2},
		{"a flock's command", engine.KindVLLM, engine.Spec{Args: flock}, 2},
		{"its own size", engine.KindVLLM, engine.Spec{Args: own}, 2},
		{"its own size with =", engine.KindVLLM, engine.Spec{Args: ownEq}, 2},
		{"its own -tp", engine.KindVLLM, engine.Spec{Args: ownTP}, 2},
		{"its own GPUs", engine.KindVLLM, engine.Spec{Args: serveArgs, Env: []string{"CUDA_VISIBLE_DEVICES=0"}}, 2},
	}
	for _, c := range cases {
		spec := withTensorParallel(c.spec, c.kind, c.gpus)
		if !slices.Equal(spec.Args, c.spec.Args) {
			t.Errorf("%s: args %v, want %v", c.name, spec.Args, c.spec.Args)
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
	if !strings.Contains(out.String(), "vLLM split across 2 GPUs.") {
		t.Errorf("output does not say the split:\n%s", out.String())
	}
}

// Review of TW0, finding 1: setup saves a Solo provider's command in
// engine_args (flock.go, any mode but multi), so a saved command must not stop
// the split.
func TestASoloProvidersSavedCommandIsSplitToo(t *testing.T) {
	useGPUs(t, 2)
	var started engine.Spec
	captureStart(t, &started)
	cfg := startConfig(t)
	cfg.Provider.EngineArgs = slices.Clone(vllmSpec.Args)
	var out strings.Builder
	_ = maybeStart(engine.KindVLLM, vllmSpec, cfg, Options{Yes: true}, true, Streams{Out: &out, Err: &out}, nil)
	if !strings.Contains(strings.Join(started.Args, " "), "--tensor-parallel-size 2") {
		t.Errorf("started %v, want --tensor-parallel-size 2", started.Args)
	}
}
