package engine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
)

// MinVLLMVersion is the oldest vLLM release Flockadoo supports, for vLLM and
// vLLM Metal (which reports the vLLM release it runs). The YaRN override is a
// complete rope_parameters dict (command.go), which needs the transformers 5
// handling every release from 0.30 has; an older vLLM reads rope_scaling,
// ignores the override and serves past the model's context with no error.
// flockadoo-server refuses a flock pin below the same release
// (pkg/flock.MinVLLMVersion).
const MinVLLMVersion = "0.30.0"

// ErrEngineTooOld marks an engine release older than Flockadoo supports.
var ErrEngineTooOld = errors.New("unsupported engine release")

// MinLlamaBuild is the oldest llama.cpp build Flockadoo supports: the one the
// client pins (llamacpp.json), the only one its serve flags are tested on.
const MinLlamaBuild = 13501

// TooOld reports whether version is a release older than Flockadoo supports. A
// version that cannot be read ("", "dev") is not treated as old.
func TooOld(kind Kind, version string) bool {
	if kind == KindLlamaCpp {
		digits, ok := strings.CutPrefix(version, "b")
		n, err := strconv.Atoi(digits)
		// The build is a count of git commits. A shallow clone counts only the
		// few it fetched, so a low number says nothing about its age.
		return ok && err == nil && n >= 1000 && n < MinLlamaBuild
	}
	return nodeapi.Newer(MinVLLMVersion, version)
}

func minRelease(kind Kind) string {
	if kind == KindLlamaCpp {
		return "b" + strconv.Itoa(MinLlamaBuild)
	}
	return MinVLLMVersion
}

// Needs names the oldest supported release: "vLLM 0.30.0 or newer". vLLM Metal
// is counted by the vLLM release it runs.
func Needs(kind Kind) string {
	if kind == KindVLLMMetal {
		kind = KindVLLM
	}
	return Label(kind) + " " + minRelease(kind) + " or newer"
}

// CheckVersion is TooOld as an error that names the release, the minimum and
// what to do; nil when the release is supported or unknown.
func CheckVersion(kind Kind, version string) error {
	if !TooOld(kind, version) {
		return nil
	}
	return fmt.Errorf("%w: %s %s is older than Flockadoo supports (%s). Stop it if it is running, then run flockadoo setup to install a supported release",
		ErrEngineTooOld, Label(kind), version, Needs(kind))
}
