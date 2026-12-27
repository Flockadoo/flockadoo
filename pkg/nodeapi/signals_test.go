package nodeapi

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/version"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// running makes this process version v that has seen no update signal.
func running(t *testing.T, v string) {
	t.Helper()
	prev := version.Version
	version.Version = v
	NoteLatest("")
	t.Cleanup(func() {
		version.Version = prev
		NoteLatest("")
	})
}

func get(t *testing.T, transport http.RoundTripper) (status int, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func answers(status int, body io.Reader) http.RoundTripper {
	return &versionTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}, nil
	})}
}

func TestARefusedClientWaitsHalfAnHour(t *testing.T) {
	if got := HealthInterval(&ErrUpgradeRequired{}, time.Minute); got != 30*time.Minute {
		t.Errorf("waits %v, want 30m", got)
	}
}

// The operator is told of a 426 whether or not the caller reads its body, and
// the caller still gets the body.
func TestARefusalIsRecordedByTheTransport(t *testing.T) {
	running(t, "1.0.0")
	const body = `{"min_version":"1.2.0","latest_version":"1.4.0","download_url":"https://example.test/dl"}`
	if status, got := get(t, answers(http.StatusUpgradeRequired, strings.NewReader(body))); status != http.StatusUpgradeRequired || got != body {
		t.Errorf("the caller got %d %q", status, got)
	}
	want := Snapshot{Status: UpdateRequired, Min: "1.2.0", Latest: "1.4.0", DownloadURL: "https://example.test/dl"}
	if got := State(); got != want {
		t.Errorf("state %+v, want %+v", got, want)
	}
}

// A 426 whose body breaks off is still a refusal; the half that arrived is not
// used.
func TestARefusalWithABrokenBodyIsStillARefusal(t *testing.T) {
	running(t, "1.0.0")
	broken := io.MultiReader(strings.NewReader(`{"min_version":"1.2.0"}`), iotest.ErrReader(errors.New("connection reset")))
	if status, got := get(t, answers(http.StatusUpgradeRequired, broken)); status != http.StatusUpgradeRequired || got != "" {
		t.Errorf("the caller got %d %q, want 426 and no body", status, got)
	}
	if got := State(); got != (Snapshot{Status: UpdateRequired}) {
		t.Errorf("state %+v, want required and nothing else", got)
	}
}

// A refusal that does not name the newest release keeps the one already known.
func TestARefusalKeepsTheKnownLatest(t *testing.T) {
	running(t, "1.0.0")
	NoteLatest("1.4.0")
	NoteRequired("1.2.0", "", "")
	if got := State(); got.Latest != "1.4.0" || got.Status != UpdateRequired {
		t.Errorf("state %+v, want required with 1.4.0 as the latest", got)
	}
	NoteRequired("1.2.0", "1.5.0", "")
	if got := State().Latest; got != "1.5.0" {
		t.Errorf("latest %q, want 1.5.0", got)
	}
}

// Not every answer names the newest release: one that does not says nothing
// about updates.
func TestAnAnswerWithoutTheLatestVersionChangesNothing(t *testing.T) {
	running(t, "1.0.0")
	NoteLatest("1.4.0")
	before := State()
	if status, got := get(t, answers(http.StatusOK, strings.NewReader("ok"))); status != http.StatusOK || got != "ok" {
		t.Errorf("the caller got %d %q", status, got)
	}
	if got := State(); got != before || got.Status != UpdateAvailable {
		t.Errorf("state %+v, was %+v", got, before)
	}
}

func TestATransportWithoutABaseUsesTheDefault(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	resp, err := (&http.Client{Transport: &versionTransport{}}).Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status %d", resp.StatusCode)
	}
}

// A base that answers nothing at all must not bring the client down.
func TestNoAnswerIsPassedOn(t *testing.T) {
	refused := errors.New("refused")
	for _, want := range []error{nil, refused} {
		transport := &versionTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, want })}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node.test/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, got := transport.RoundTrip(req)
		if resp != nil {
			_ = resp.Body.Close()
			t.Errorf("a response from nowhere: %v", resp)
		}
		if !errors.Is(got, want) {
			t.Errorf("err = %v, want %v", got, want)
		}
	}
}

// A release may leave out its minor or patch number: those are 0. A
// fourth number is ignored. A version that starts with a sign is not a release.
func TestNewerReadsShortAndOddVersions(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		want            bool
	}{
		{"2", "1.9.9", true},
		{"1.3", "1.2.9", true},
		{"1.2", "1.2.0", false},
		{"1.2.1", "1.2", true},
		{"1.2.4.9", "1.2.3", true},
		{"1.3.0-rc1", "1.2.0", true},
		{"+2.0.0", "1.0.0", false},
		{"-2.0.0", "1.0.0", false},
		{"", "1.0.0", false},
		{"1.2.0", "1.3.0", false},
		{"1.9.9", "2.0.0", false},
	} {
		if got := Newer(tc.latest, tc.current); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}
