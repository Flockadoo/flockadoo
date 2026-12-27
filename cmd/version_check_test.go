package main

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/version"
)

// These tests run as a release. It is set once, before any test: a console
// that main started goes on reading it after main has returned.
func init() { version.Version = "1.0.0" }

// releases is a platform that names each release in turn, the last one for
// good. An empty one is an outage. asked is when each question came.
func releases(t *testing.T, latest ...string) (url string, asked *[]time.Duration) {
	t.Helper()
	asked = &[]time.Duration{}
	var start time.Time
	return serveInMemory(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/client/version" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		if start.IsZero() {
			start = time.Now()
		}
		*asked = append(*asked, time.Since(start))
		v := latest[min(len(*asked), len(latest))-1]
		if v == "" {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = fmt.Fprintf(w, `{"latest":%q,"min_supported":"0.0.0"}`, v)
	}), asked
}

// The running client asks for the newest release every 15 minutes. It logs an
// outage once until an answer comes, and an update once until it changes.
func TestTheClientWatchesForAnUpdate(t *testing.T) {
	emptyHome(t)
	logs := observeLogs(t)
	url, asked := releases(t, "", "", "1.1.0", "1.1.0", "1.0.0", "1.1.0", "")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 91*time.Minute)
		defer cancel()
		watchClientVersion(ctx, url)

		var minutes []int
		for _, at := range *asked {
			minutes = append(minutes, int(at/time.Minute))
		}
		if want := []int{0, 15, 30, 45, 60, 75, 90}; !slices.Equal(minutes, want) {
			t.Errorf("asked after %v minutes, want %v", minutes, want)
		}
		var got []string
		for _, e := range logs.All() {
			got = append(got, fmt.Sprintf("%d %s", int(e.Time.Sub(start)/time.Minute), e.Message))
		}
		const update = "Update available: 1.0.0 -> 1.1.0. Run 'flockadoo update' then restart."
		want := []string{"0 version check skipped", "30 " + update, "75 " + update, "90 version check skipped"}
		if !slices.Equal(got, want) {
			t.Errorf("logged %q, want %q", got, want)
		}
	})
}

// The platform has 30 seconds to answer.
func TestAVersionCheckGivesUp(t *testing.T) {
	emptyHome(t)
	logs := observeLogs(t)
	url := serveInMemory(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		watchClientVersion(ctx, url)
		if got := logs.All(); len(got) != 1 || got[0].Time.Sub(start) != 30*time.Second {
			t.Errorf("logged %v, want one skipped check after 30s", got)
		}
	})
}

// A container is updated from outside, and without a platform there is nobody
// to ask: the watch ends at once.
func TestWhoDoesNotWatchForAnUpdate(t *testing.T) {
	emptyHome(t)
	url, asked := releases(t, "1.1.0")
	for name, tc := range map[string]struct{ docker, url string }{
		"in Docker":   {"1", url},
		"no platform": {"", ""},
	} {
		t.Setenv("FLOCKADOO_IN_DOCKER", tc.docker)
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			watchClientVersion(ctx, tc.url)
			if waited := time.Since(start); waited != 0 {
				t.Errorf("%s: watched for %v", name, waited)
			}
		})
	}
	if len(*asked) != 0 {
		t.Errorf("asked for the newest release %d times", len(*asked))
	}
}

// At start the client prints an update, and an outage does not stop it.
func TestTheVersionCheckAtStart(t *testing.T) {
	emptyHome(t)
	for latest, want := range map[string][2]string{
		"1.1.0": {"Update available: 1.0.0 -> 1.1.0. Run 'flockadoo update' then restart.\n", ""},
		"1.0.0": {"", ""},
		"":      {"", "version check skipped: GET /api/client/version returned 502\n"},
	} {
		url, _ := releases(t, latest)
		stdout, stderr := output(t, func() { checkClientVersion(url) })
		if stdout != want[0] || stderr != want[1] {
			t.Errorf("latest %q: printed %q and %q, want %q", latest, stdout, stderr, want)
		}
	}
	t.Setenv("FLOCKADOO_IN_DOCKER", "1")
	url, asked := releases(t, "1.1.0")
	if stdout, _ := output(t, func() { checkClientVersion(url) }); stdout != "" || len(*asked) != 0 {
		t.Errorf("in Docker: printed %q after %d questions", stdout, len(*asked))
	}
}

// `flockadoo update --check` asks the server of the config it is given, else
// of the one in the home folder. The newest release here is never newer, so
// nothing is downloaded.
func TestUpdateCheckAsksTheConfiguredServer(t *testing.T) {
	home := emptyHome(t)
	given, givenAsked := releases(t, "1.0.0")
	usual, usualAsked := releases(t, "1.0.0")
	path := writeConfig(t, t.TempDir(), "provider:\n  url: "+given+"\n")
	writeConfig(t, filepath.Join(home, ".config", "flockadoo"), "provider:\n  url: "+usual+"\n")

	for i, args := range [][]string{{"--check", "--config", path}, {"--check"}} {
		var err error
		stdout, _ := output(t, func() { err = runUpdate(args) })
		if err != nil || !strings.Contains(stdout, "flockadoo 1.0.0 is up to date.") {
			t.Errorf("update %v: %v, printed %q", args, err, stdout)
		}
		if len(*givenAsked) != 1 || len(*usualAsked) != i {
			t.Errorf("update %v: the servers were asked %d and %d times", args, len(*givenAsked), len(*usualAsked))
		}
	}
	output(t, func() {
		if err := runUpdate([]string{"--no-such-flag"}); err == nil {
			t.Error("an unknown flag was accepted")
		}
	})
}
