package winglink

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What a machine reports about itself: the GPU and the engine's version only when it knows them.
func TestReportingTheAddress(t *testing.T) {
	var got string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = strings.Join([]string{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(body)}, " ")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, " try later \n")
	}))
	defer srv.Close()
	for _, c := range []struct {
		name    string
		worker  bool
		gpu     any
		version string
		want    string
	}{
		{"a master", false, map[string]string{"name": "g"}, " 0.9.1\n",
			`/api/provider/network/ip application/json {"engine_version":"0.9.1","gpu":{"name":"g"},"headscale_node_id":"n1","winglink_ip":"198.18.0.4"}`},
		{"a worker that knows neither", true, nil, " ",
			`/api/provider/network/node/ip application/json {"headscale_node_id":"n1","winglink_ip":"198.18.0.4"}`},
	} {
		if err := ReportIP(context.Background(), srv.URL+"/", "t", c.worker, "198.18.0.4", "n1", c.gpu, c.version); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if want := "POST " + c.want; got != want {
			t.Errorf("%s: sent %s, want %s", c.name, got, want)
		}
	}

	got = ""
	if err := ReportIP(context.Background(), srv.URL, "t", true, "198.18.0.4", "n1", func() {}, ""); err == nil || got != "" {
		t.Errorf("a GPU that is no JSON: %v, sent %q", err, got)
	}
	status = http.StatusMultipleChoices // the first status that is no success
	err := ReportIP(context.Background(), srv.URL, "t", true, "198.18.0.4", "n1", nil, "")
	if want := "POST /api/provider/network/node/ip: try later"; err == nil || err.Error() != want {
		t.Errorf("refused: %v, want %s", err, want)
	}
	// A request without a body names no type for one.
	status = http.StatusOK
	if err := Leave(context.Background(), srv.URL, "t"); err != nil || got != "POST /api/provider/network/node/leave  " {
		t.Errorf("leave: %v, sent %q", err, got)
	}
}
