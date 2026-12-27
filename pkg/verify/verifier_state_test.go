package verify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
	t.Cleanup(func() { logger.SetDefaultLogger(&logger.Logger{Logger: zap.NewNop()}) })
	return logs
}

// answered is a verifier with the default timing whose model "m" has just
// had status as its answer. No server is ever asked.
func answered(t *testing.T, dir string, status Status) *Verifier {
	t.Helper()
	v := NewVerifier(listed(CatalogEntry{ID: "e1", Alias: "m"}), nil, "vllm", dir)
	id, _, stats, err := v.currentKey("m")
	if err != nil {
		t.Fatal(err)
	}
	v.states["m"] = &modelState{}
	v.answer(v.states["m"], id, stats, Result{Status: status})
	return v
}

// Decision DC2: an answer is refreshed at 10 minutes, and a verified one is
// used for 30 more. The clock is synctest's, so both limits are exact.
func TestAnAnswerAgesByTheDefaultTiming(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.json", "{}")
	synctest.Test(t, func(t *testing.T) {
		verified, failed := answered(t, dir, StatusVerified), answered(t, dir, StatusFailed)
		look := func(when string, due bool, verdict Verdict, status Status) {
			t.Helper()
			if got := verified.due("m"); got != due {
				t.Errorf("%s: due %v, want %v", when, got, due)
			}
			if got, _ := verified.Verdict("m"); got != verdict {
				t.Errorf("%s: verdict %v, want %v", when, got, verdict)
			}
			if got := verified.Status("m"); got != status {
				t.Errorf("%s: status %q, want %q", when, got, status)
			}
			if got, _ := failed.Verdict("m"); got != Refuse || failed.Status("m") != StatusFailed {
				t.Errorf("%s: a failed model is %v, %q; want it refused at any age", when, got, failed.Status("m"))
			}
		}
		look("answered now", false, Serve, StatusVerified)
		time.Sleep(10*time.Minute - time.Nanosecond)
		look("just before 10 minutes", false, Serve, StatusVerified)
		time.Sleep(time.Nanosecond)
		look("at 10 minutes", true, Serve, StatusVerified)
		time.Sleep(30*time.Minute - time.Nanosecond)
		look("just before 40 minutes", true, Serve, StatusVerified)
		time.Sleep(time.Nanosecond)
		look("at 40 minutes", true, Unavailable, "")
	})
}

// Each reason to ask again is enough alone.
func TestWhatMakesAModelDue(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config.json", "{}")
	for name, change := range map[string]func(*Verifier, *modelState){
		"no state":            func(v *Verifier, _ *modelState) { delete(v.states, "m") },
		"never answered":      func(_ *Verifier, st *modelState) { st.answered = time.Time{} },
		"the last ask failed": func(_ *Verifier, st *modelState) { st.lastErr = errors.New("outage") },
		"another entry":       func(_ *Verifier, st *modelState) { st.entryID = "e0" },
		"other files":         func(_ *Verifier, st *modelState) { st.stats = nil },
	} {
		v := answered(t, dir, StatusVerified)
		if v.due("m") {
			t.Fatal("due right after an answer")
		}
		change(v, v.states["m"])
		if !v.due("m") {
			t.Errorf("%s: not due", name)
		}
	}
	if got := answered(t, dir, StatusVerified).Status("another"); got != "" {
		t.Errorf("a model never asked about has status %q", got)
	}
}

// An outage during the first look at a new entry or new files leaves the
// health report nothing to say: the old answer was about something else.
func TestAnOutageOnANewKeyReportsNoStatus(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *world){
		"a new entry": func(t *testing.T, w *world) {
			w.lists(map[string]any{"id": "entry-9", "alias": "m", "service_type": "vllm", "is_active": true})
			if err := w.v.RefreshCatalog(t.Context()); err != nil {
				t.Fatal(err)
			}
		},
		"new files": func(t *testing.T, w *world) { writeFile(t, w.dir, "config.json", `{"model_type":"changed"}`) },
	} {
		w := newWorld(t, "m")
		w.v.SetTiming(time.Hour, time.Hour)
		w.nodeSays("verified")
		w.v.Refresh(t.Context(), "m")
		w.nodeDown()
		w.v.Refresh(t.Context(), "m")
		if got := w.v.Status("m"); got != StatusVerified {
			t.Fatalf("%s: an outage on the same key gives %q, want the last answer", name, got)
		}
		change(t, w)
		w.v.Refresh(t.Context(), "m")
		if got := w.v.Status("m"); got != "" {
			t.Errorf("%s: status %q, want none", name, got)
		}
	}
}

// lists makes the catalog hold entries from its next refresh on.
func (w *world) lists(entries ...map[string]any) {
	w.plat.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusOK, map[string]any{"object": "list", "data": entries}))
}

func TestTheRefresherAsksOnceAboutAFreshModel(t *testing.T) {
	w := newWorld(t, "m")
	w.v.SetTiming(time.Hour, time.Hour)
	w.nodeSays("verified")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	looks := 0
	w.v.RunRefresher(ctx, time.Millisecond, func() []string {
		if looks++; looks == 5 {
			cancel()
		}
		return []string{"", "m"}
	})
	if n := w.verifyCalls(); n != 1 {
		t.Errorf("%d verify-model calls in %d looks, want 1", n, looks)
	}
	if _, asked := w.v.states[""]; asked {
		t.Error("a model without a name was refreshed")
	}
}

func TestAChangedCatalogMakesEveryModelDue(t *testing.T) {
	m := map[string]any{"id": "entry-1", "alias": "m", "service_type": "vllm", "is_active": true}
	w := newWorld(t, "m")
	w.v.SetTiming(time.Hour, time.Hour)
	w.nodeSays("verified")
	w.v.Refresh(t.Context(), "m")
	refresh := func() {
		t.Helper()
		if err := w.v.RefreshCatalog(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if w.v.due("m") {
		t.Error("due although the catalog is the same")
	}
	w.lists(m, map[string]any{"id": "entry-2", "alias": "m2", "service_type": "vllm", "is_active": true})
	refresh()
	if !w.v.due("m") {
		t.Error("not due although the catalog changed")
	}

	w.plat.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusBadGateway, map[string]string{"error": "down"}))
	if err := w.v.RefreshCatalog(t.Context()); err == nil {
		t.Error("a catalog that could not be read is no error")
	}
	if _, ok := w.v.CatalogClient().Get("m2"); !ok {
		t.Error("a catalog that could not be read lost its models")
	}
	if err := NewVerifier(nil, nil, "vllm", "").RefreshCatalog(t.Context()); err != nil {
		t.Errorf("without a catalog: %v", err)
	}
}

// The context gate turns a verified model down; it says nothing about one the
// server has not verified.
func TestTheReportGatesOnlyAVerifiedModelOnItsContext(t *testing.T) {
	for _, tc := range []struct {
		says string
		live int64
		want Status
	}{
		{"verified", 1000, StatusVerified},
		{"verified", 999, StatusFailed},
		{"pending", 999, StatusPending},
	} {
		w := newWorld(t, "m")
		w.lists(map[string]any{"id": "entry-1", "alias": "m", "service_type": "vllm", "is_active": true, "max_model_len": 1000})
		if err := w.v.RefreshCatalog(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.nodeSays(tc.says)
		got := w.v.ApplyToModels(t.Context(), nil, []llm.Model{{ID: "m", MaxModelLen: tc.live}})[0]
		if got.VerificationStatus != string(tc.want) {
			t.Errorf("%s with a context of %d: %q, want %q", tc.says, tc.live, got.VerificationStatus, tc.want)
		}
	}
}

// engineList is an engine whose model list is resp and err.
type engineList struct {
	llm.Client
	resp *llm.ListModelsResponse
	err  error
}

func (e engineList) ListModels(context.Context) (*llm.ListModelsResponse, error) {
	return e.resp, e.err
}

func TestAnUnreadableContextFailsAndIsLoggedAsUnreadable(t *testing.T) {
	full := &llm.ListModelsResponse{Models: []llm.Model{{ID: "m", MaxModelLen: 1000}}}
	for name, tc := range map[string]struct {
		engine   llm.Client
		required int64
		want     Status
		logged   string
	}{
		"read":              {engineList{resp: full}, 1000, StatusVerified, ""},
		"below":             {engineList{resp: full}, 1001, StatusFailed, "model context below catalog max_model_len; failing verification"},
		"an error":          {engineList{resp: full, err: errors.New("no")}, 1000, StatusFailed, "model context unreadable; failing verification against catalog max_model_len"},
		"no list":           {engineList{}, 1000, StatusFailed, "model context unreadable; failing verification against catalog max_model_len"},
		"no limit is asked": {engineList{}, 0, StatusVerified, ""},
	} {
		logs := observeLogs(t)
		m := &llm.Model{ID: "m", VerificationStatus: string(StatusVerified)}
		applyContextGate(t.Context(), tc.engine, m, CatalogEntry{MaxModelLen: &tc.required})
		logged := ""
		for _, e := range logs.All() {
			logged += e.Message
		}
		if m.VerificationStatus != string(tc.want) || logged != tc.logged {
			t.Errorf("%s: %q, logged %q; want %q, %q", name, m.VerificationStatus, logged, tc.want, tc.logged)
		}
	}
}

func TestWhichErrorsAreAnOutage(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	_, refused := NewServerClient(gone.URL+"//", "k").VerifyModel(t.Context(), verifyModelRequest{})
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{refused, true},
		{&NodeStatusError{Code: 499}, false},
		{&NodeStatusError{Code: 500}, true},
		{&NodeStatusError{Code: 404}, true},
		{&NodeStatusError{Code: 401}, false},
	} {
		if got := unavailable(tc.err); got != tc.want {
			t.Errorf("%v: an outage %v, want %v", tc.err, got, tc.want)
		}
	}
	if refused == nil {
		t.Error("a server that is gone answered")
	}
}

func TestTheClientsKeepTheirAddressAndTimeout(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "http://h": "http://h", "http://h/a//": "http://h/a"} {
		if got := NewCatalog(in, "", "").baseURL; got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
	// A server that never answers holds a refresh up for this long at most.
	if c, s := NewCatalog("", "", "").client.Timeout, NewServerClient("", "").client.Timeout; c != 30*time.Second || s != 30*time.Second {
		t.Errorf("timeouts %v and %v, want 30s", c, s)
	}
}

func TestTheVerdictLogKeepsOneVerdictForEachSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "verdicts.json")
	log := NewVerdictLog(path)
	m := VerdictRecord{Alias: "m", ServiceType: "vllm", Revision: "aaa", Status: StatusVerified}
	others := []VerdictRecord{
		{Alias: "m2", ServiceType: "vllm", Revision: "aaa", Status: StatusPending},
		{Alias: "m", ServiceType: "llama_cpp", Revision: "aaa", Status: StatusStale},
		{Alias: "m", ServiceType: "vllm", Revision: "bbb", Status: StatusFailed},
	}
	record := func(r VerdictRecord) {
		t.Helper()
		if err := log.Record(r); err != nil {
			t.Fatal(err)
		}
	}
	last := func(r VerdictRecord) Status {
		got, ok := log.Last(r.Alias, r.ServiceType, r.Revision)
		if ok != (got.Status != "") {
			t.Errorf("%+v found: %v", got, ok)
		}
		return got.Status
	}
	for _, r := range others {
		record(r)
	}
	if got := last(m); got != "" {
		t.Errorf("a snapshot never judged is %q", got)
	}
	record(m)
	m.Status = StatusFailed
	record(m)
	for _, r := range append(others, m) {
		if got := last(r); got != r.Status {
			t.Errorf("%s %s at %s is %q, want %q", r.Alias, r.ServiceType, r.Revision, got, r.Status)
		}
	}
	if f, err := log.read(); err != nil || len(f.Verdicts) != 4 {
		t.Errorf("%d verdicts, %v; want the second one on m in place of the first", len(f.Verdicts), err)
	}

	// A log that cannot be read is started again.
	if err := os.WriteFile(path, []byte("not JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := last(m); got != "" {
		t.Errorf("an unreadable log says %q", got)
	}
	record(m)
	if f, err := log.read(); err != nil || len(f.Verdicts) != 1 {
		t.Errorf("%d verdicts, %v; want one in a new log", len(f.Verdicts), err)
	}
}

// The verdict is kept for the commit whose folder was measured; a flat folder
// has none, so it is kept for the commit the engine serves.
func TestTheVerdictIsKeptForTheCommitMeasured(t *testing.T) {
	logs := observeLogs(t)
	log := NewVerdictLog(filepath.Join(t.TempDir(), "verdicts.json"))
	v := NewVerifier(listed(), nil, "vllm", "")
	v.record("m", "anywhere", StatusVerified) // no log is set: nothing to keep
	v.SetVerdictLog(log)
	v.SetRevision("served")
	v.record("m", filepath.Join("hub", "snapshots", "measured"), StatusVerified)
	v.record("m", filepath.Join("models", "flat"), StatusFailed)
	for rev, want := range map[string]Status{"measured": StatusVerified, "served": StatusFailed} {
		if got, _ := log.Last("m", "vllm", rev); got.Status != want {
			t.Errorf("%s is %q, want %q", rev, got.Status, want)
		}
	}
	if logs.Len() != 0 {
		t.Errorf("logged %v for verdicts that were kept", logs.All())
	}

	file := writeBytes(t, "a-file", nil)
	v.SetVerdictLog(NewVerdictLog(filepath.Join(file, "verdicts.json")))
	v.record("m", "flat", StatusVerified)
	if logs.FilterMessage("could not keep the model verdict").Len() != 1 {
		t.Errorf("logged %v, want the verdict that could not be kept", logs.All())
	}
}
