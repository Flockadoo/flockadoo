package capprobe

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// answering is a server that gives every request one answer and counts them.
func answering(t *testing.T, status int, body string) (*httptest.Server, func() int) {
	t.Helper()
	calls := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls <- struct{}{}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { return len(calls) }
}

// Only a 2xx answer with a body is read as JSON. Any other body, such as a
// proxy's error page, is handed back as it is.
func TestWhichPlatformAnswersAreRead(t *testing.T) {
	for name, tc := range map[string]struct {
		status   int
		body     string
		read     bool // the caller wants the answer
		fails    bool
		revision int64
	}{
		"a 200 with JSON":              {200, `{"revision":7}`, true, false, 7},
		"a 200 that is not JSON":       {200, `<html>`, true, true, 0},
		"a 200 nobody reads":           {200, `<html>`, false, false, 0},
		"a 200 with nothing but space": {200, " \n", true, false, 0},
		"a 300":                        {300, `<html>`, true, false, 0},
		"a 500":                        {500, `<html>`, true, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := answering(t, tc.status, tc.body)
			var dep deployment
			var out any
			if tc.read {
				out = &dep
			}
			code, raw, err := callJSON(t.Context(), srv.Client(), http.MethodGet, srv.URL, "k", nil, out)
			if code != tc.status || string(raw) != tc.body {
				t.Errorf("answer = %d %q, want %d %q", code, raw, tc.status, tc.body)
			}
			if (err != nil) != tc.fails {
				t.Errorf("error = %v, want one: %v", err, tc.fails)
			}
			if dep.Revision != tc.revision {
				t.Errorf("revision = %d, want %d", dep.Revision, tc.revision)
			}
		})
	}
}

// A call the platform refuses fails the report, which is then sent again. The
// error names the call, and nothing is sent after it. Only a call with a body
// says it is JSON.
func TestARefusedCallFailsTheReport(t *testing.T) {
	const deploymentPath, reportPath = "/api/provider/capabilities/deployment", "/api/provider/capabilities"
	all := []string{"GET " + deploymentPath, "POST " + deploymentPath, "POST " + reportPath}
	for refused, want := range []string{
		"GET capabilities/deployment: 409 no",
		"POST capabilities/deployment: 409 no",
		"POST capabilities: 409 no",
	} {
		t.Run(all[refused], func(t *testing.T) {
			calls := make(chan string, 16)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := r.Method + " " + r.URL.Path
				calls <- call
				wantType := ""
				if r.Method == http.MethodPost {
					wantType = "application/json"
				}
				if got := r.Header.Get("Content-Type"); got != wantType {
					t.Errorf("%s has content type %q, want %q", call, got, wantType)
				}
				if call == all[refused] {
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte("no\n"))
					return
				}
				_, _ = w.Write([]byte(`{"revision":1}`))
			}))
			t.Cleanup(srv.Close)
			err := report(t.Context(), srv.Client(), srv.URL, "k", "fp", []Outcome{Supported})
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
			if len(calls) != refused+1 {
				t.Errorf("%d calls, want %d", len(calls), refused+1)
			}
		})
	}
}

// Without a platform address or an API key there is nobody to report to.
func TestNothingIsReportedWithoutAnAccount(t *testing.T) {
	srv, calls := answering(t, http.StatusOK, `{}`)
	for name, w := range map[string]*Watcher{
		"no key":     {PlatformURL: srv.URL},
		"no address": {APIKey: "k"},
		"neither":    {},
	} {
		if err := w.publish(t.Context(), "fp", []Outcome{Supported}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := calls(); n != 0 {
		t.Errorf("%d calls to the platform without a key", n)
	}
	if err := (&Watcher{PlatformURL: srv.URL, APIKey: "k"}).publish(t.Context(), "", nil); err == nil || calls() != 0 {
		t.Errorf("an unknown deployment was reported (error %v, %d calls)", err, calls())
	}
}

// Only a 2xx can prove a feature. A 200 that fails the check may be the
// model's doing (soft); a status outside 2xx is judged by itself.
func TestWhatAnEngineAnswerProves(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   probeResult
	}{
		"a 200 that passes": {200, toolCallAnswer, probeResult{outcome: Supported}},
		"a 200 that fails":  {200, textAnswer, probeResult{outcome: Unsupported, soft: true}},
		"a 300":             {300, toolCallAnswer, probeResult{outcome: Unverified}},
		"a 400":             {400, toolCallAnswer, probeResult{outcome: Unsupported}},
	} {
		srv, _ := answering(t, tc.status, tc.body)
		if got := probe(t.Context(), srv.Client(), srv.URL, "m", "tools"); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// What each check accepts, and the nearest answer it does not.
func TestWhichAnswersPass(t *testing.T) {
	message := func(m string) string { return `{"choices":[{"message":` + m + `}]}` }
	content := func(c string) string { return message(`{"content":"` + strings.ReplaceAll(c, `"`, `\"`) + `"}`) }
	for _, tc := range []struct {
		check, answer string
		want          bool
	}{
		{"tools", toolCallAnswer, true},
		{"tools", message(`{"tool_calls":[]}`), false},
		{"tools", message(`{"tool_calls":[{"function":{"name":""}}]}`), false},
		{"tools", `{"choices":[]}`, false},
		{"tools", `not JSON`, false},
		{"json_object", content(`{"a":1}`), true},
		{"json_object", content(`ok`), false},
		{"json_schema", content(`{"ok":true,"name":"ping"}`), true},
		{"json_schema", content(`{"ok":true}`), false},
		{"json_schema", content(`{"name":"ping"}`), false},
		{"json_schema", content(`ok`), false},
		{"logprobs", `{"choices":[{"logprobs":{"content":[{"token":"ok"}]}}]}`, true},
		{"logprobs", `{"choices":[{"logprobs":{"content":[]}}]}`, false},
		{"logprobs", `{"choices":[{"logprobs":null}]}`, false},
	} {
		if got := probePassed(tc.check, []byte(tc.answer)); got != tc.want {
			t.Errorf("%s: %s passed = %v, want %v", tc.check, tc.answer, got, tc.want)
		}
	}
}
