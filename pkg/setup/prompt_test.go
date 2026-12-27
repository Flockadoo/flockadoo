package setup

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

var errTerminal = errors.New("test: the terminal is gone")

func TestAPromptShowsItsDefaultAndTakesItOnAnEmptyLine(t *testing.T) {
	for _, tc := range []struct{ def, in, shown, want string }{
		{"8080", "\n", "Port [8080]: ", "8080"},
		{"8080", " 9090 \n", "Port [8080]: ", "9090"},
		{"", "\n", "Port: ", ""},
	} {
		var out bytes.Buffer
		got, err := promptLine(strings.NewReader(tc.in), &out, "Port", tc.def)
		if err != nil || got != tc.want || out.String() != tc.shown {
			t.Errorf("default %q, answer %q: got %q, %v after showing %q; want %q after %q", tc.def, tc.in, got, err, out.String(), tc.want, tc.shown)
		}
	}
}

// The end of the input is the default; a broken input is an error.
func TestAPromptTellsTheEndOfTheInputFromABrokenOne(t *testing.T) {
	got, err := promptLine(strings.NewReader(""), io.Discard, "Port", "8080")
	if got != "8080" || !errors.Is(err, io.EOF) {
		t.Errorf("at the end of the input: %q, %v; want the default and io.EOF", got, err)
	}
	got, err = promptLine(iotest.ErrReader(errTerminal), io.Discard, "Port", "8080")
	if got != "" || !errors.Is(err, errTerminal) {
		t.Errorf("broken input: %q, %v; want its error and no answer", got, err)
	}
}

func TestAYesNoQuestionDefaultsToYes(t *testing.T) {
	for in, want := range map[string]bool{"": true, "\n": true, "y\n": true, "n\n": false, "No\n": false} {
		got, err := promptYes(strings.NewReader(in), io.Discard, "Start it?")
		if err != nil || got != want {
			t.Errorf("answer %q = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, err := promptYes(iotest.ErrReader(errTerminal), io.Discard, "Start it?"); got || !errors.Is(err, errTerminal) {
		t.Errorf("broken input = %v, %v; want no and its error", got, err)
	}
}

func TestAChoiceIsOneOfTheNumbersShown(t *testing.T) {
	for in, want := range map[string]int{"1\n": 1, "3\n": 3, "\n": 2, "": 2} {
		var out bytes.Buffer
		got, err := promptChoice(strings.NewReader(in), &out, 3, 2)
		if err != nil || got != want {
			t.Errorf("answer %q = %d, %v; want %d", in, got, err, want)
		}
		if out.String() != "Choose 1-3 [2]: " {
			t.Errorf("asked %q", out.String())
		}
	}
	for _, in := range []string{"0\n", "4\n", "-1\n", "two\n"} {
		if got, err := promptChoice(strings.NewReader(in), io.Discard, 3, 2); err == nil || got != 0 || !strings.Contains(err.Error(), "invalid choice") {
			t.Errorf("answer %q = %d, %v; want a refusal", in, got, err)
		}
	}
	if _, err := promptChoice(iotest.ErrReader(errTerminal), io.Discard, 3, 2); !errors.Is(err, errTerminal) {
		t.Errorf("broken input: %v, want its error", err)
	}
}

// A file is not a terminal: nothing prompts from one, and no spinner is drawn
// into one.
func TestAFileIsNotATerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	if isTTY(f) || interactiveReader(f) || writerIsTTY(f) {
		t.Error("a regular file counts as a terminal")
	}
	if err := SpinWhile(f, "Working", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(f.Name()); err != nil || string(got) != "Working...\n" {
		t.Errorf("wrote %q, %v; want one plain line", got, err)
	}
	if isTTY(nil) || isTTY(f) {
		t.Error("no file, or a closed one, counts as a terminal")
	}
	if interactiveReader(strings.NewReader("")) || writerIsTTY(io.Discard) {
		t.Error("a stream that is not a file counts as a terminal")
	}
}

func TestFitWidthOnATerminalOneColumnWide(t *testing.T) {
	if got := fitWidth("hello", 1); got != "hello" {
		t.Errorf("fitWidth at one column = %q, want the line as it is", got)
	}
}
