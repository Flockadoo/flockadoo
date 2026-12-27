package hardware

import (
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
)

func TestMemInfoIsReadInBytes(t *testing.T) {
	for name, text := range map[string]string{
		"as Linux writes it": "MemTotal:       1000 kB\nMemFree:           7 kB\nMemAvailable:    250 kB\n",
		"without units":      "MemAvailable: 250\n\nodd\nMemTotal: 1000",
	} {
		got, err := ParseMemInfo(strings.NewReader(text))
		if want := (MemInfo{Total: 1024000, Available: 256000}); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, want)
		}
	}
}

// A machine that has used all its memory is not one whose memory is unknown.
func TestNoMemoryAvailableIsAnAnswer(t *testing.T) {
	got, err := ParseMemInfo(strings.NewReader("MemTotal: 1000 kB\nMemAvailable: 0 kB\n"))
	if want := (MemInfo{Total: 1024000}); err != nil || got != want {
		t.Errorf("%+v, %v; want %+v", got, err, want)
	}
}

// Memory that could not be read is an error, never 0 bytes free.
func TestIncompleteMemInfoIsAnError(t *testing.T) {
	const whole = "MemTotal: 1000 kB\nMemAvailable: 250 kB\n"
	reset := errors.New("read failed")
	for name, r := range map[string]io.Reader{
		"empty":            strings.NewReader(""),
		"no MemAvailable":  strings.NewReader("MemTotal: 1000 kB\n"),
		"no MemTotal":      strings.NewReader("MemAvailable: 250 kB\n"),
		"a total of 0":     strings.NewReader("MemTotal: 0 kB\nMemAvailable: 0 kB\n"),
		"not a number":     strings.NewReader("MemTotal: 1000 kB\nMemAvailable: lots kB\n"),
		"the read stopped": io.MultiReader(strings.NewReader(whole), iotest.ErrReader(reset)),
	} {
		if got, err := ParseMemInfo(r); err == nil || got != (MemInfo{}) {
			t.Errorf("%s: %+v, %v; want an error", name, got, err)
		}
	}
	if _, err := ParseMemInfo(iotest.ErrReader(reset)); !errors.Is(err, reset) {
		t.Errorf("err = %v, want the read's own error", err)
	}
}

func TestThisMachinesMemoryIsReadOnlyOnLinux(t *testing.T) {
	got, err := ReadMemInfo()
	if runtime.GOOS != "linux" {
		if !errors.Is(err, ErrMemInfoUnsupported) {
			t.Errorf("err = %v, want ErrMemInfoUnsupported", err)
		}
		return
	}
	if err != nil || got.Total <= 0 || got.Available > got.Total {
		t.Errorf("%+v, %v; want this machine's memory", got, err)
	}
}
