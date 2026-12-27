package winglink

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func engineSays(t *testing.T, remote map[string]any) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(remote)
	}))
	t.Cleanup(srv.Close)
	_, err := FetchEngine(context.Background(), srv.URL, "t", false)
	return err
}

// The client sends requests to the address the server names, so only an
// address on the flock's Winglink network is taken.
func TestAnEngineAddressOutsideWinglinkIsRefused(t *testing.T) {
	for _, host := range []string{
		"169.254.169.254", "169.254.169.254:80/latest/meta-data#", "127.0.0.1", "10.0.0.1",
		"198.20.0.1", "metadata.internal", "198.18.0.2/x", "198.18.0.2@evil.example", "",
	} {
		if err := engineSays(t, map[string]any{"host": host, "port": 8000}); err == nil {
			t.Errorf("host %q was accepted", host)
		}
		if host == "" {
			continue
		}
		for _, args := range [][]string{{"--headless", "--master-addr", host}, {"--master-addr=" + host}} {
			if err := engineSays(t, map[string]any{"host": "198.18.0.2", "port": 8000, "extra_args": args}); err == nil {
				t.Errorf("%v was accepted", args)
			}
		}
	}
	for _, port := range []int{-1, 65536} {
		if err := engineSays(t, map[string]any{"host": "198.18.0.2", "port": port}); err == nil {
			t.Errorf("port %d was accepted", port)
		}
	}
}

func TestAWinglinkEngineAddressIsTaken(t *testing.T) {
	for _, remote := range []map[string]any{
		{"host": "198.18.0.2", "port": 8000, "extra_args": []string{"--master-addr", "198.19.255.254", "--headless"}},
		{"login_server": "https://wl.example"},
		{"host": "198.18.0.2", "port": 65535},
		{"host": "198.18.0.2", "port": 8000, "extra_args": []string{"--headless", "--master-addr"}}, // names no address
	} {
		if err := engineSays(t, remote); err != nil {
			t.Errorf("%v: %v", remote, err)
		}
	}
}
