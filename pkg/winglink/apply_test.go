package winglink

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/engine"
)

func TestStatusAnsweredWithoutIP(t *testing.T) {
	if !statusAnswered([]byte(`{"BackendState":"NeedsLogin","Self":null}`)) {
		t.Fatal("logged-out daemon should count as up")
	}
	if statusAnswered(nil) || statusAnswered([]byte("Logged out.")) {
		t.Fatal("non-json must not count as up")
	}
}

func TestParseStatusOfflineKeepsAddress(t *testing.T) {
	st, err := parseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"n1","Online":false,"TailscaleIPs":["198.18.0.1"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if st.Online || st.IP != "198.18.0.1" || st.ID != "n1" {
		t.Fatalf("state = %+v", st)
	}
	st, err = parseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"n1","Online":true,"TailscaleIPs":["198.18.0.1"]}}`))
	if err != nil || !st.Online {
		t.Fatalf("online = %+v %v", st, err)
	}
	st, err = parseStatus([]byte(`{"BackendState":"NeedsLogin","Self":{"ID":"n1","Online":true,"Expired":true,"TailscaleIPs":["198.18.0.4"]}}`))
	if err != nil || st.Online {
		t.Fatalf("expired node must not count as online: %+v %v", st, err)
	}
}

func TestReuseOnlineNodeSkipsFreshKey(t *testing.T) {
	online := nodeState{IP: "198.18.0.4", ID: "n1", Online: true}
	if reuseOnlineNode(true, online) {
		t.Fatal("a new auth key must not reuse the old network (that deletes the unused one-shot key)")
	}
	if !reuseOnlineNode(false, online) {
		t.Fatal("reconnect without a new key should reuse an online node")
	}
	if reuseOnlineNode(false, nodeState{IP: "198.18.0.4", Online: false}) {
		t.Fatal("offline node is not reusable")
	}
	if reuseOnlineNode(false, nodeState{Online: true}) {
		t.Fatal("online without an IPv4 is not reusable")
	}
}

func TestPendingAuthKeyTreatsLeftoverAsFresh(t *testing.T) {
	if !pendingAuthKey("tskey-new", "tskey-new") {
		t.Fatal("caller-supplied key is a pending join")
	}
	if !pendingAuthKey("", "tskey-leftover") {
		t.Fatal("leftover key after Exchange + failed BringUp is still a pending join")
	}
	if pendingAuthKey("", "") {
		t.Fatal("no leftover means this machine already joined")
	}
	online := nodeState{IP: "198.18.0.4", ID: "n1", Online: true}
	if reuseOnlineNode(pendingAuthKey("", "tskey-leftover"), online) {
		t.Fatal("leftover key must not reuse the old network or clearAuthKey would spend it")
	}
	if !reuseOnlineNode(pendingAuthKey("", ""), online) {
		t.Fatal("reconnect with no leftover should reuse an online node")
	}
}

func TestUpArgsReconnectsWithoutKey(t *testing.T) {
	if strings.Join(upArgs("http://127.0.0.1:8444", ""), " ") != "up --login-server http://127.0.0.1:8444" {
		t.Fatal(upArgs("http://127.0.0.1:8444", ""))
	}
	const key = "tskey-auth-test"
	path := "/home/ubuntu/.local/share/flockadoo/winglink/auth-key"
	got := strings.Join(upArgs("http://127.0.0.1:8444", path), " ")
	want := "up --login-server http://127.0.0.1:8444 --auth-key file:" + path
	if got != want || strings.Contains(got, key) {
		t.Fatalf("argv = %q", got)
	}
}

func TestRootArgv(t *testing.T) {
	bin, argv := rootArgv(0, "/usr/bin/winglink", "up", "--auth-key", "k")
	if bin != "/usr/bin/winglink" || len(argv) != 3 || argv[0] != "up" {
		t.Fatalf("root argv = %s %v", bin, argv)
	}
	bin, argv = rootArgv(1000, "/home/ubuntu/.local/share/flockadoo/winglink/winglinkd")
	if bin != "sudo" || strings.Join(argv, " ") != "-n -- /home/ubuntu/.local/share/flockadoo/winglink/winglinkd" {
		t.Fatalf("user argv = %s %v", bin, argv)
	}
}

func TestApplyKeepsLoopbackOnEmptyRemote(t *testing.T) {
	spec := engine.ServeSpec(engine.KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "", engine.ServeOpts{})
	got := Apply(spec, Remote{})
	if got.CommandLine() != spec.CommandLine() {
		t.Fatalf("empty remote changed the command: %s", got.CommandLine())
	}
}

func TestApplyMasterFlags(t *testing.T) {
	spec := engine.ServeSpec(engine.KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "", engine.ServeOpts{ToolCallParser: "hermes"})
	got := Apply(spec, Remote{
		Host: "198.18.0.1",
		Port: 8000,
		ExtraArgs: []string{
			"--nnodes", "2", "--node-rank", "0", "--master-addr", "198.18.0.1", "--headless",
		},
		Env: []string{"VLLM_HOST_IP=198.18.0.1"},
	})
	line := got.CommandLine()
	if !strings.Contains(line, "--host 198.18.0.1") || strings.Contains(line, "127.0.0.1") {
		t.Fatalf("host not replaced: %s", line)
	}
	if !strings.Contains(line, "--tool-call-parser hermes") || !strings.Contains(line, "--nnodes 2") {
		t.Fatalf("flags = %s", line)
	}
	if len(got.Env) != 1 || got.URL != "http://198.18.0.1:8000" {
		t.Fatalf("env/url = %v %s", got.Env, got.URL)
	}
}

func TestApplyLlamaHasNoVLLMEnv(t *testing.T) {
	spec := engine.ServeSpec(engine.KindLlamaCpp, "llama-server", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct-GGUF", engine.ServeOpts{GGUFFile: "q.gguf"})
	got := Apply(spec, Remote{Host: "198.18.0.2", Port: 8081})
	if len(got.Env) != 0 || !strings.Contains(got.CommandLine(), "--host 198.18.0.2") {
		t.Fatalf("llama = %s env %v", got.CommandLine(), got.Env)
	}
}

// A server that names nothing changes nothing; a flag the command lacks is added, whatever is last on it.
func TestApplyAddsWhatIsMissing(t *testing.T) {
	spec := engine.Spec{Args: []string{"serve", "--port"}}
	if got := Apply(spec, Remote{}); !reflect.DeepEqual(got, spec) {
		t.Errorf("an empty remote: %+v, want %+v", got, spec)
	}
	got := Apply(engine.Spec{Args: []string{"serve", "--host"}}, Remote{Host: "198.18.0.1"})
	if want := []string{"serve", "--host", "--host", "198.18.0.1"}; !reflect.DeepEqual(got.Args, want) {
		t.Errorf("args %q, want %q", got.Args, want)
	}
}
