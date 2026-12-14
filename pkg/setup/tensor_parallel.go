package setup

import (
	"context"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/Flockadoo/flockadoo/pkg/compat"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// countGPUs is the machine's dedicated NVIDIA GPUs; 0 without a reading, on
// unified memory, or when the GPUs are not all of one kind. Tests replace it.
var countGPUs = func(ctx context.Context) int {
	hw, err := compat.Detect(ctx)
	if err != nil || hw == nil || hw.MemoryKind != compat.MemoryVRAM || hw.MixedGPUs {
		return 0
	}
	return hw.GPUCount
}

// maxTensorParallel keeps the size a divisor of every listed model's attention
// heads (Qwen2.5-7B has 28): vLLM refuses to start otherwise.
const maxTensorParallel = 4

// withTensorParallel splits a vLLM (CUDA) model across the machine's GPUs
// (rented trusted provider plan, TW0): unasked, vLLM uses one. The size is the
// largest power of two up to maxTensorParallel. A flock's command (--nnodes),
// and one that sets the size or its GPUs itself, is left as it is.
func withTensorParallel(spec engine.Spec, kind engine.Kind, gpus int) engine.Spec {
	if kind != engine.KindVLLM || gpus < 2 || engine.NNodes(spec.Args) > 0 || setsTensorParallel(spec) {
		return spec
	}
	size := 1 << (bits.Len(uint(min(gpus, maxTensorParallel))) - 1)
	spec.Args = append(slices.Clone(spec.Args), "--tensor-parallel-size", strconv.Itoa(size))
	return spec
}

func setsTensorParallel(spec engine.Spec) bool {
	for _, a := range spec.Args {
		if a == "-tp" || a == "--tensor-parallel-size" || strings.HasPrefix(a, "--tensor-parallel-size=") {
			return true
		}
	}
	for _, kv := range spec.Env {
		if strings.HasPrefix(kv, "CUDA_VISIBLE_DEVICES=") {
			return true
		}
	}
	return false
}

// tensorParallelNote is the line saying the split; empty without one.
func tensorParallelNote(spec engine.Spec) string {
	for i, a := range spec.Args {
		if a == "--tensor-parallel-size" && i+1 < len(spec.Args) {
			return fmt.Sprintf("vLLM split across %s GPUs.", spec.Args[i+1])
		}
	}
	return ""
}
