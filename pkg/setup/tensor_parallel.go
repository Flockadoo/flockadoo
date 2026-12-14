package setup

import (
	"context"
	"slices"
	"strconv"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/compat"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// countGPUs is the machine's dedicated NVIDIA GPUs; 0 without a reading or on
// unified memory. Tests replace it.
var countGPUs = func(ctx context.Context) int {
	hw, err := compat.Detect(ctx)
	if err != nil || hw == nil || hw.MemoryKind != compat.MemoryVRAM {
		return 0
	}
	return hw.GPUCount
}

// withTensorParallel splits a vLLM (CUDA) model across every GPU of the machine
// (rented trusted provider plan, TW0): unasked, vLLM uses one. A saved command
// (a flock's, built by the server) is left as it is. vLLM refuses to start
// when the model's attention heads do not divide by the count.
func withTensorParallel(spec engine.Spec, kind engine.Kind, cfg *config.Config, gpus int) engine.Spec {
	if kind != engine.KindVLLM || gpus < 2 || len(cfg.Provider.EngineArgs) > 0 {
		return spec
	}
	spec.Args = append(slices.Clone(spec.Args), "--tensor-parallel-size", strconv.Itoa(gpus))
	return spec
}
