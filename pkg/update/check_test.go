package update

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A server that never answers must not leave the operator watching a spinner
// for minutes: the check stops and names the server.
func TestApplyStopsWaitingForASilentServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	old := checkTimeout
	checkTimeout = 100 * time.Millisecond
	t.Cleanup(func() { checkTimeout = old })

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := Apply(ctx, srv.URL, "", true, &out)
	if err == nil {
		t.Fatal("Apply = nil from a server that never answered")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("waited %s, past the check timeout", took)
	}
	if !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("err = %v, want it to name the server and say it did not answer", err)
	}
}

// No write access to the install folder: say to run it with sudo.
func TestInstallErrorPermission(t *testing.T) {
	err := installError(fmt.Errorf("install new binary: rename a b: %w", fs.ErrPermission))
	if err == nil || !strings.Contains(err.Error(), "sudo flockadoo update") {
		t.Fatalf("err = %v", err)
	}
	// Any other failure passes through unchanged.
	other := fmt.Errorf("install new binary: %w", fs.ErrNotExist)
	if got := installError(other); got.Error() != other.Error() {
		t.Fatalf("other = %v", got)
	}
}
