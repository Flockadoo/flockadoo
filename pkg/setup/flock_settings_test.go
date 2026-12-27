package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/winglink"
)

const (
	sessionPath    = "/api/provider/network/session"
	previewPath    = "/api/provider/network/join/preview"
	nodeEnginePath = "/api/provider/network/node/engine"
	enginePath     = "/api/provider/network/engine"
)

// flockServer answers the flock's routes and records what was asked. The fake
// srvform wants a provider key on the join routes, where a client has none.
type flockServer struct {
	mu      sync.Mutex
	replies map[string]flockReply // by "METHOD path"
	asked   map[string][]string   // the bearer of each request
}

type flockReply struct {
	status int
	body   map[string]any
}

func newFlockServer(t *testing.T) (*flockServer, *config.Config) {
	t.Helper()
	s := &flockServer{replies: map[string]flockReply{}, asked: map[string][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		route := r.Method + " " + r.URL.Path
		s.asked[route] = append(s.asked[route], strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		reply, ok := s.replies[route]
		if !ok {
			reply = flockReply{http.StatusNotFound, map[string]any{"error": "not found"}}
		}
		w.WriteHeader(reply.status)
		_ = json.NewEncoder(w).Encode(reply.body)
	}))
	t.Cleanup(srv.Close)
	cfg := config.Defaults()
	cfg.Provider.URL, cfg.Provider.APIKey = srv.URL, "sk-owner"
	return s, cfg
}

func (s *flockServer) set(route string, reply flockReply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[route] = reply
}

// bearers are the credentials route was asked with, one for each request.
func (s *flockServer) bearers(route string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked[route])
}

func answer(body map[string]any) flockReply { return flockReply{http.StatusOK, body} }

func refusal(status int, msg string) flockReply {
	return flockReply{status, map[string]any{"error": msg}}
}

var flockSession = map[string]any{
	"flock_mode": "multi", "name": "flock1", "model": "org/m", "model_display_name": "M",
	"service_type": "vllm", "vllm_version": "0.31.0", "master_gpu": "NVIDIA GB10",
}

// The key decides what this machine is: a provider key of a Team Flock is its
// master, a join code is a worker, anything else serves alone.
func TestTheKeyDecidesWhatThisMachineIsInAFlock(t *testing.T) {
	shared := flockSettings{Name: "flock1", Model: "org/m", DisplayName: "M", ServiceType: "vllm", VLLMVersion: "0.31.0", MasterGPU: "NVIDIA GB10"}
	master, worker := shared, shared
	master.Role, worker.Role = "master", "worker"
	for _, tc := range []struct {
		name, key, route string
		reply            flockReply
		want             flockSettings
		wantErr          string
	}{
		{"an owner's flock", "sk-owner", "GET " + sessionPath, answer(flockSession), master, ""},
		{"a Solo flock", "sk-owner", "GET " + sessionPath, answer(map[string]any{"flock_mode": "single"}), flockSettings{Role: "single"}, ""},
		{"a server that does not answer", "sk-owner", "GET " + sessionPath, refusal(500, "database down"), flockSettings{Role: "single"}, "database down"},
		{"a flock without a model", "sk-owner", "GET " + sessionPath, answer(map[string]any{"flock_mode": "multi", "name": "flock1", "model": " "}), flockSettings{}, "flock flock1 has no model set"},
		{"a join code", "join-abc", "POST " + previewPath, answer(flockSession), worker, ""},
		{"a spent join code", "join-abc", "POST " + previewPath, refusal(404, "unknown code"), flockSettings{}, "join code: "},
		{"a join code of a flock without a model", "join-abc", "POST " + previewPath, answer(map[string]any{"flock_mode": "multi"}), flockSettings{}, "flock this flock has no model set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg := newFlockServer(t)
			cfg.Provider.APIKey = tc.key
			srv.set(tc.route, tc.reply)
			got, err := flockPlanReal(cfg)
			if got != tc.want {
				t.Errorf("plan %+v, want %+v", got, tc.want)
			}
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("err %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestDecideFlock(t *testing.T) {
	for _, tc := range []struct {
		key, mode string
		err       error
		want      string
	}{
		{"sk-owner", "multi", nil, "master"},
		{"sk-owner", "single", nil, "single"},
		{"sk-owner", "multi", context.DeadlineExceeded, "single"},
		{"join-abc", "", nil, "worker"},
	} {
		if got := decideFlock(tc.key, tc.mode, tc.err); got != tc.want {
			t.Errorf("decideFlock(%q, %q, %v) = %q, want %q", tc.key, tc.mode, tc.err, got, tc.want)
		}
	}
}

// The engine route answers before the master has a Winglink address, without a
// login server; the session has it then.
func TestTheLoginServerComesFromTheSessionWhenTheEngineRouteHasNone(t *testing.T) {
	srv, cfg := newFlockServer(t)
	srv.set("GET "+enginePath, answer(map[string]any{"host": "198.18.0.1", "port": 8000}))
	srv.set("GET "+sessionPath, answer(map[string]any{"login_server": "https://login.example"}))
	if got := loginServer(t.Context(), cfg, false); got != "https://login.example" {
		t.Errorf("login server %q, want the session's", got)
	}
}

// A machine that serves alone has no flock command to reload.
func TestAMachineOutsideAFlockReloadsNothing(t *testing.T) {
	if err := refreshFlockEngine(t.Context(), nil); err != nil {
		t.Errorf("no config: %v", err)
	}
	srv, cfg := newFlockServer(t)
	if err := refreshFlockEngine(t.Context(), cfg); err != nil {
		t.Errorf("a Solo provider: %v", err)
	}
	if n := len(srv.bearers("GET " + enginePath)); n != 0 {
		t.Errorf("asked the server for a flock command %d times", n)
	}
}

// A worker the owner removed is told so, before anything touches Winglink.
func TestARemovedWorkerIsToldToJoinAgain(t *testing.T) {
	worker := func(t *testing.T) (*flockServer, *config.Config) {
		srv, cfg := newFlockServer(t)
		cfg.Provider.APIKey, cfg.Provider.FlockRole, cfg.Provider.NodeToken = "join-spent", "worker", "node-tok"
		srv.set("GET "+nodeEnginePath, refusal(http.StatusUnauthorized, "invalid node token"))
		return srv, cfg
	}
	check := func(t *testing.T, srv *flockServer, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "the owner removed this machine") {
			t.Errorf("err %v, want the removal", err)
		}
		if got := srv.bearers("GET " + nodeEnginePath); !slices.Equal(got, []string{"node-tok"}) {
			t.Errorf("asked with %v, want once with the node token", got)
		}
	}
	t.Run("at a start", func(t *testing.T) {
		srv, cfg := worker(t)
		check(t, srv, refreshFlockEngine(t.Context(), cfg))
	})
	t.Run("in setup", func(t *testing.T) {
		srv, cfg := worker(t)
		check(t, srv, prepareFlockReal(cfg, &engine.Spec{}))
		if cfg.Provider.NodeToken != "" || cfg.Provider.FlockRole != "" {
			t.Errorf("still enrolled: role %q, token %q", cfg.Provider.FlockRole, cfg.Provider.NodeToken)
		}
	})
}

// A join code or a key the server refuses stops setup there.
func TestARefusedJoinOrEnrolmentStopsSetup(t *testing.T) {
	for _, tc := range []struct{ name, key, path string }{
		{"a join code", "join-abc", "/api/provider/network/join"},
		{"the master's enrolment", "sk-owner", "/api/provider/network/enroll"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg := newFlockServer(t)
			cfg.Provider.APIKey = tc.key
			srv.set("GET "+sessionPath, answer(flockSession))
			srv.set("POST "+tc.path, refusal(403, "refused by the server"))
			err := prepareFlockReal(cfg, &engine.Spec{})
			if err == nil || !strings.Contains(err.Error(), "refused by the server") {
				t.Errorf("err %v, want the server's refusal", err)
			}
			if cfg.Provider.FlockRole != "" || cfg.Provider.NodeToken != "" {
				t.Errorf("enrolled anyway: role %q, token %q", cfg.Provider.FlockRole, cfg.Provider.NodeToken)
			}
		})
	}
}

// The flock's command keeps the vLLM this machine was set up with.
func TestTheFlocksCommandKeepsTheEngineBinary(t *testing.T) {
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	spec := engine.Spec{Bin: "/opt/mine/vllm", Args: []string{"serve", "org/m"}}
	got, err := applyFlock(flockVLLMConfig(""), spec, winglink.Remote{HFRevision: curSHA})
	if err != nil || got.Bin != "/opt/mine/vllm" {
		t.Errorf("bin %q, %v; want /opt/mine/vllm", got.Bin, err)
	}
	spec.Bin = ""
	if got, err = applyFlock(flockVLLMConfig(""), spec, winglink.Remote{HFRevision: curSHA}); err != nil || got.Bin == "" {
		t.Errorf("bin %q, %v; want the one the config leads to", got.Bin, err)
	}
}

// The flock's commit, when it is already on disk, is not downloaded again.
func TestAFlockCommitOnDiskIsNotDownloadedAgain(t *testing.T) {
	w := newRevisionWorld(t)
	t.Setenv("HF_HUB_CACHE", w.hub)
	w.cache(t, "org/m", curSHA, "")
	var got [][]string
	fakeFetch(t, 1000*sizedGB, &got)
	if err := downloadFlockRevision(vllmConfig(curSHA), revisionEntry(), Options{}, Streams{Out: &w.out}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("downloaded %v", got)
	}
}

// `flockadoo flock` reads the config it is given, or the one in its usual
// place. Both of these stop before the server or Winglink is reached.
func TestFlockReadsTheConfigItIsGiven(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	usual := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	solo, master := config.Defaults(), config.Defaults()
	master.Provider.FlockRole = "master"
	given := filepath.Join(t.TempDir(), "config.yaml")
	for path, cfg := range map[string]*config.Config{usual: solo, given: master} {
		if err := config.Save(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	broken := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, broken, "provider: [")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"its usual place", []string{"leave"}, "this machine is not in a flock"},
		{"--config", []string{"leave", "--config", given}, "the flock's master"},
		{"a broken config", []string{"leave", "--config", broken}, "parse configuration"},
		{"an unknown flag", []string{"leave", "--now"}, "-now"},
	} {
		var out, errOut bytes.Buffer
		err := RunFlock(t.Context(), tc.args, Streams{Out: &out, Err: &errOut})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.want)
		}
	}
	var errOut bytes.Buffer
	if err := RunFlock(t.Context(), []string{"--help"}, Streams{Err: &errOut}); err != nil || !strings.Contains(errOut.String(), "flockadoo flock leave") {
		t.Errorf("--help = %v, %q; want the usage", err, errOut.String())
	}
}
