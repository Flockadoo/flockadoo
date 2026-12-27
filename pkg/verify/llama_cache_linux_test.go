package verify

import "testing"

// llama.cpp's own order on Linux: LLAMA_CACHE, XDG_CACHE_HOME, ~/.cache.
func TestTheLlamaCacheIsFoundTheWayLlamaCppFindsIt(t *testing.T) {
	for _, tc := range []struct{ llama, xdg, home, want string }{
		{"/llama", "/xdg", "/home/u", "/llama"},
		{" ", "/xdg", "/home/u", "/xdg/llama.cpp"},
		{"", " ", "/home/u", "/home/u/.cache/llama.cpp"},
		{"", "", "", ""},
	} {
		t.Setenv("LLAMA_CACHE", tc.llama)
		t.Setenv("XDG_CACHE_HOME", tc.xdg)
		t.Setenv("HOME", tc.home)
		if got, err := DefaultLlamaCacheDir(); got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%+v: %q, %v", tc, got, err)
		}
	}
}
