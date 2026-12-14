package setup

import (
	"context"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// countGPUs is the machine's dedicated NVIDIA GPUs. Tests replace it.
var countGPUs = func(context.Context) int { return 0 }

func withTensorParallel(spec engine.Spec, _ engine.Kind, _ *config.Config, _ int) engine.Spec {
	return spec
}
