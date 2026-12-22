package setup

import (
	"context"
	"fmt"
	"strings"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// engineState is what setup found, or installed, for the chosen engine.
type engineState struct {
	engine.Detected
	// autoStart is false when the engine is missing, or the operator kept
	// one that setup would have replaced.
	autoStart bool
	// unsupported is an installed engine older than Flockadoo supports that is
	// still in place: it is never started.
	unsupported bool
}

// ensureEngine makes sure the engine of kind is installed at the release this
// machine needs, asking before it installs or reinstalls. An external engine
// is the operator's, except on a flock worker.
func ensureEngine(cfg *config.Config, opts Options, kind engine.Kind, plan flockSettings, external bool, io Streams) (engineState, error) {
	detected := detectEngine(kind)
	// A llama-server the provider built can be anywhere: engine_bin names it.
	if bin := cfg.Provider.EngineBin; kind == engine.KindLlamaCpp && cfg.Provider.Engine == string(kind) && bin != "" && engine.ResolveBin(kind, bin) == bin {
		detected = engine.Detected{Kind: kind, Bin: bin, Found: true}
	}
	autoStart := true
	pinned := ""
	if kind == engine.KindVLLM {
		pinned = strings.TrimSpace(plan.VLLMVersion)
	}
	// First-time workers must wait for the master's pin. An existing vLLM
	// install is not a pin — joining with it starts a mixed-version flock.
	// Enrolled re-runs keep going when the engine route omits the version
	// (transient fetch miss); those machines already joined.
	if plan.Role == "worker" && kind == engine.KindVLLM && pinned == "" && !cfg.EnrolledWorker() {
		return engineState{}, fmt.Errorf("this flock has no vLLM version yet. Run setup on the master first")
	}
	// Every machine installs the pin, and the client refuses a release below
	// the minimum, so such a pin would stop the whole flock.
	if pinned != "" && engine.TooOld(kind, pinned) {
		return engineState{}, fmt.Errorf("this flock pins vLLM %s, and Flockadoo needs vLLM %s or newer. Ask the flock's owner to change the vLLM version on the Nodes page", pinned, engine.MinVLLMVersion)
	}
	unsupported := false
	if detected.Found && (!external || plan.Role == "worker") {
		have := engine.InstalledVersion(context.Background(), detected.Bin) //nolint:forbidigo // the wizard has no caller context yet (CLU-4, item K1); InstalledVersion bounds the call itself
		var notice, question, kept, want string
		switch {
		case pinned != "" && have != "" && have != pinned:
			question = fmt.Sprintf("vLLM %s is installed. This flock uses vLLM %s. Reinstall it now?", have, pinned)
			kept = fmt.Sprintf("Leaving vLLM %s installed. This flock uses vLLM %s, so it may not start.", have, pinned)
			want = pinned
		case engine.TooOld(kind, have):
			unsupported = true
			notice = fmt.Sprintf("%s %s is installed. Flockadoo needs %s.", engine.Label(kind), have, engine.Needs(kind))
			question = "Reinstall it now?"
			kept = fmt.Sprintf("Leaving %s %s installed. The client will not serve through it. Run flockadoo setup again to install a supported release.", engine.Label(kind), have)
		}
		if question != "" {
			if notice != "" {
				_, _ = fmt.Fprintln(io.Out, notice)
			}
			reinstall := opts.Yes || plan.Role == "worker"
			if !reinstall {
				ok, err := promptYes(io.In, io.Out, question)
				if err != nil {
					return engineState{}, err
				}
				reinstall = ok
			}
			if reinstall {
				release := "vLLM " + want
				if want == "" {
					release = "the current " + engine.Label(kind) + " release"
				}
				_, _ = fmt.Fprintf(io.Out, "Installing %s...\n", release)
				if err := installEngine(context.Background(), kind, want, io.Out); err != nil { //nolint:forbidigo // the wizard has no caller context yet (CLU-4, item K1)
					if plan.Role == "worker" {
						// Exchange spends the join code. Do not enroll on the
						// wrong (or now-missing) vLLM after a failed reinstall.
						return engineState{}, fmt.Errorf("install %s: %w", release, err)
					}
					_, _ = fmt.Fprintf(io.Err, "install failed: %v\n", err)
					autoStart = false
				} else {
					detected = detectEngine(kind)
					unsupported = false
				}
			} else {
				autoStart = false
				_, _ = fmt.Fprintln(io.Err, kept)
			}
		}
	}
	if !detected.Found && external && plan.Role != "worker" {
		autoStart = false
	} else if !detected.Found {
		doInstall := opts.Install || (plan.Role == "worker")
		if !doInstall && !opts.Yes {
			q := fmt.Sprintf("%s is not installed. Install it now?", engine.Label(kind))
			if detected.Unusable != "" {
				q = fmt.Sprintf("%s at %s cannot run (%s). Reinstall it now?", engine.Label(kind), detected.Bin, detected.Unusable)
			}
			ok, err := promptYes(io.In, io.Out, q)
			if err != nil {
				return engineState{}, err
			}
			doInstall = ok
		}
		if doInstall {
			_, _ = fmt.Fprintf(io.Out, "Installing %s...\n", engine.Label(kind))
			if err := installEngine(context.Background(), kind, pinned, io.Out); err != nil { //nolint:forbidigo // the wizard has no caller context yet (CLU-4, item K1)
				if plan.Role == "worker" {
					return engineState{}, fmt.Errorf("install %s: %w", engine.Label(kind), err)
				}
				_, _ = fmt.Fprintf(io.Err, "install failed: %v\n", err)
				autoStart = false
			} else {
				detected = detectEngine(kind)
			}
		} else {
			autoStart = false
			_, _ = fmt.Fprintf(io.Out, "Skipping install. You can install %s later and re-run flockadoo setup.\n", kind)
		}
	}
	return engineState{Detected: detected, autoStart: autoStart, unsupported: unsupported}, nil
}
