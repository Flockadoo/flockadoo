package update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func releaseSays(t *testing.T, latest string) (Release, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"latest": latest})
	}))
	t.Cleanup(srv.Close)
	return FetchRelease(context.Background(), srv.URL)
}

// The version becomes part of the download address, and GitHub resolves "..",
// so anything but three numbers could name another repository's release.
func TestAVersionThatIsNotThreeNumbersIsRefused(t *testing.T) {
	for _, latest := range []string{
		"99.0.0-x/../../../../../other/repo/releases/download/v1",
		"99.0.0+/../x", "99.0.0/..", "99.0.0?a=b", "99.0.0#x", "99.0.0%2f..",
		"99.0.0-rc1", "99.0", "99.0.0.1", " 99.0.0", "99.0.0\n", "latest", "..",
	} {
		if rel, err := releaseSays(t, latest); err == nil {
			t.Errorf("%q was accepted: %s", latest, assetURL(rel, "a.zip"))
		}
	}
}

func TestAReleaseVersionIsAccepted(t *testing.T) {
	for _, latest := range []string{"0.49.3", "v0.49.3", "10.200.3000"} {
		if _, err := releaseSays(t, latest); err != nil {
			t.Errorf("%q: %v", latest, err)
		}
	}
}
