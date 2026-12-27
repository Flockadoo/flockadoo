package hfget

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Progress goes to Out, and nowhere when there is none: a program that prints
// must not bring the client down.
func TestAProgramsOutputGoesToOutIfThereIsOne(t *testing.T) {
	prints := &recorder{do: func(_ call, stdout, stderr io.Writer) error {
		_, err := io.WriteString(stdout, "progress,")
		_, err2 := io.WriteString(stderr, "warning,")
		return errors.Join(err, err2)
	}}
	for name, run := range map[string]func(out io.Writer) error{
		"hf": func(out io.Writer) error {
			return Downloader{HF: "hf", Run: prints.run, Out: out}.Download(t.Context(), "baai/bge-m3", sha, nil)
		},
		"uv": func(out io.Writer) error {
			dir := filepath.Join(t.TempDir(), "venv-hf")
			if err := os.Mkdir(dir, 0o755); err != nil {
				return err
			}
			_, err := Venv{Dir: dir, UV: "uv", Run: prints.run, Out: out}.Ensure(t.Context())
			return err
		},
	} {
		if err := run(nil); err != nil {
			t.Errorf("%s without an Out: %v", name, err)
		}
		var out bytes.Buffer
		if err := run(&out); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !bytes.HasPrefix(out.Bytes(), []byte("progress,warning,")) {
			t.Errorf("%s: Out got %q, want what the program printed", name, out.String())
		}
	}
}
