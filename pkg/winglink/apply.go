package winglink

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// Remote is the Winglink bind and the distributed flags from the server.
type Remote struct {
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	ExtraArgs   []string `json:"extra_args"`
	Env         []string `json:"env"`
	Command     string   `json:"command"`
	Role        string   `json:"role"`
	LoginServer string   `json:"login_server"`
	VLLMVersion string   `json:"vllm_version"`
	MasterGPU   string   `json:"master_gpu"`
	// HFRevision is the commit every machine in the flock serves (model
	// revisions F1); empty from a server before F1 or for a build without
	// revisions.
	HFRevision string `json:"hf_revision,omitempty"`
}

// network is Winglink's address range. The server's headscale hands out
// nothing else, and the client sends requests to the addresses it names.
var network = netip.MustParsePrefix("198.18.0.0/15")

// check refuses a command whose addresses are not on Winglink.
func (r Remote) check() error {
	if r.Port < 0 || r.Port > 65535 {
		return fmt.Errorf("the server named %d as the engine's port", r.Port)
	}
	var addresses []string
	if r.Host != "" || r.Port != 0 {
		addresses = append(addresses, r.Host)
	}
	for i, a := range r.ExtraArgs {
		if v, ok := strings.CutPrefix(a, "--master-addr="); ok {
			addresses = append(addresses, v)
		} else if a == "--master-addr" && i+1 < len(r.ExtraArgs) {
			addresses = append(addresses, r.ExtraArgs[i+1])
		}
	}
	for _, a := range addresses {
		if ip, err := netip.ParseAddr(a); err != nil || !network.Contains(ip) {
			return fmt.Errorf("the server named %q as an engine address, which is not on the flock's network (%s)", a, network)
		}
	}
	return nil
}

// Apply merges the server command onto the local serve flags.
// Catalog flags already on spec stay. The host, port, env, and extra args change.
func Apply(spec engine.Spec, remote Remote) engine.Spec {
	if remote.Host != "" {
		spec.Args = setFlag(spec.Args, "--host", remote.Host)
	}
	if remote.Port > 0 {
		spec.Args = setFlag(spec.Args, "--port", strconv.Itoa(remote.Port))
		spec.URL = fmt.Sprintf("http://%s:%d", remote.Host, remote.Port)
	}
	if len(remote.ExtraArgs) > 0 {
		spec.Args = append(spec.Args, remote.ExtraArgs...)
	}
	if len(remote.Env) > 0 {
		spec.Env = append(append([]string{}, spec.Env...), remote.Env...)
	}
	return spec
}

func setFlag(args []string, name, value string) []string {
	out := append([]string(nil), args...)
	for i := 0; i < len(out)-1; i++ {
		if out[i] == name {
			out[i+1] = value
			return out
		}
	}
	return append(out, name, value)
}
