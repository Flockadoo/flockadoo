package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWaitUntilDashboardReady(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitUntilDashboard(ctx, srv.URL+"/", time.Millisecond, nil); err != nil {
		t.Fatalf("waitUntilDashboard() = %v, want nil", err)
	}
}

func TestWaitUntilDashboardComesUp(t *testing.T) {
	var open atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !open.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	go func() {
		time.Sleep(80 * time.Millisecond)
		open.Store(true)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitUntilDashboard(ctx, srv.URL+"/", 20*time.Millisecond, nil); err != nil {
		t.Fatalf("waitUntilDashboard() = %v, want nil after server became ready", err)
	}
}

func TestWaitUntilDashboardTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := waitUntilDashboard(ctx, srv.URL+"/", 10*time.Millisecond, nil)
	if err == nil {
		t.Fatal("waitUntilDashboard() = nil, want timeout error")
	}
}

func TestWaitUntilDashboardProcessDied(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := waitUntilDashboard(ctx, "http://127.0.0.1:1/", 10*time.Millisecond, func() bool { return false })
	if err == nil {
		t.Fatal("waitUntilDashboard() = nil, want process-exited error")
	}
}

func TestDashboardReadyRejectsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	if dashboardReady(context.Background(), srv.URL+"/") {
		t.Fatal("dashboardReady() = true, want false for 503")
	}
}

// Only a 2xx means the dashboard is up.
func TestDashboardReadyRejectsARedirectStatus(t *testing.T) {
	for status, want := range map[int]bool{200: true, 299: true, 300: false} {
		url := serveInMemory(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		if got := dashboardReady(t.Context(), url); got != want {
			t.Errorf("status %d: ready = %v, want %v", status, got, want)
		}
	}
}

// The dashboard is asked every 200ms unless the caller names an interval.
func TestHowOftenTheDashboardIsAsked(t *testing.T) {
	for given, want := range map[time.Duration]time.Duration{
		0:               200 * time.Millisecond,
		-time.Second:    200 * time.Millisecond,
		3 * time.Second: 3 * time.Second,
	} {
		asked := 0
		url := serveInMemory(t, func(w http.ResponseWriter, _ *http.Request) {
			if asked++; asked == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		})
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			if err := waitUntilDashboard(t.Context(), url, given, nil); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took != want || asked != 2 {
				t.Errorf("interval %v: ready after %v and %d questions, want %v and 2", given, took, asked, want)
			}
		})
	}
}

// The server waits up to 15 seconds for the gateway before the dashboard
// opens. The tray must wait longer than that.
func TestTheTrayOutwaitsTheFirstGatewayDial(t *testing.T) {
	if dashboardWaitTimeout <= 15*time.Second {
		t.Errorf("the tray gives up after %v", dashboardWaitTimeout)
	}
}
