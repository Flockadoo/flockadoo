package setup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/compat"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// What setup reads from the machine itself: the GPUs, through a fake
// nvidia-smi, and the terminal, through a pseudo-terminal.

// TestMain replaces these for every other test.
var (
	realChooseShare = chooseShare
	realCountGPUs   = countGPUs
)

// nvidiaSMI makes a fake nvidia-smi the only program on PATH. It answers the
// CSV query with csv and the XML one with xml; empty, it fails.
func nvidiaSMI(t *testing.T, csv, xml string) {
	t.Helper()
	dir := t.TempDir()
	script(t, filepath.Join(dir, "nvidia-smi"), `case "$1" in
--query-gpu*) answer='`+csv+`' ;;
-x) answer='`+xml+`' ;;
*) exit 0 ;;
esac
[ -n "$answer" ] && echo "$answer"
`)
	t.Setenv("PATH", dir)
}

const (
	rtx4090  = "NVIDIA GeForce RTX 4090, 580.1, 24564, 14324, 10240, GPU-1"
	rtx3090  = "NVIDIA GeForce RTX 3090, 580.1, 24564, 1000, 23564, GPU-2"
	sparkRow = "NVIDIA GB10, 580.1, [N/A], [N/A], [N/A], GPU-3"
)

func TestTheGPUsToSplitAModelAcross(t *testing.T) {
	for _, tc := range []struct {
		name, csv string
		want      int
	}{
		{"two of a kind", rtx4090 + "\n" + rtx4090, 2},
		{"two kinds", rtx4090 + "\n" + rtx3090, 0},
		{"two sharing the system's memory", sparkRow + "\n" + sparkRow, 0},
		{"none", "", 0},
	} {
		nvidiaSMI(t, tc.csv, "")
		if got := realCountGPUs(t.Context()); got != tc.want {
			t.Errorf("%s: %d GPUs, want %d", tc.name, got, tc.want)
		}
	}
}

// The share chosen for a start comes from the memory read then.
func TestTheShareIsChosenFromTheMachinesMemory(t *testing.T) {
	nvidiaSMI(t, sparkRow, "")
	hw, err := compat.Detect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if engine.MemoryShare(hw.MemoryTotalBytes, hw.MemoryFreeBytes/2) <= 0 {
		t.Skip("too little memory is free here to choose a share") //nolint:forbidigo // reads this machine's real memory, which may be in use
	}
	got := realChooseShare(t.Context(), soloVLLM(), engine.KindVLLM, serveArgs)
	if got.Share <= 0 || got.TotalBytes != hw.MemoryTotalBytes {
		t.Errorf("chose %+v, want a share of %d bytes", got, hw.MemoryTotalBytes)
	}
}

// 9 GiB of weights and a 32,768-token context need 14.8 GiB; 10 are free.
func TestTheRealFitCheckReadsTheCatalogAndTheGPU(t *testing.T) {
	nvidiaSMI(t, rtx4090, "")
	plat := catalogPlatform(t, row("org/m", "vllm", map[string]any{
		"min_size_bytes": 9 * fitGiB, "max_model_len": 32768, "kv_cache_bytes_per_token": 128 << 10,
	}))
	cfg := fitConfig()
	cfg.Provider.URL = plat.URL
	var dnf *compat.DoesNotFit
	if err := realStartFit(t.Context(), cfg, nil); !errors.As(err, &dnf) {
		t.Errorf("realStartFit = %v, want DoesNotFit", err)
	}
}

func smiXML(product string) string {
	return "<nvidia_smi_log><attached_gpus>1</attached_gpus><gpu><product_name>" + product +
		"</product_name><fb_memory_usage><total>24564 MiB</total><used>1 MiB</used><free>24563 MiB</free></fb_memory_usage>" +
		"<utilization><gpu_util>0 %</gpu_util></utilization></gpu></nvidia_smi_log>"
}

// The GPU a flock member reports is the one nvidia-smi names, or none.
func TestTheGPUReportedToTheFlock(t *testing.T) {
	for _, tc := range []struct{ name, xml, want string }{
		{"a GPU", smiXML("NVIDIA GeForce RTX 4090"), "NVIDIA GeForce RTX 4090"},
		{"a GPU without a name", smiXML(""), ""},
		{"an unknown GPU", smiXML("Unknown"), ""},
		{"nvidia-smi fails", "", ""},
	} {
		nvidiaSMI(t, "", tc.xml)
		checkGPU(t, tc.name, tc.want)
	}
	t.Setenv("PATH", t.TempDir())
	checkGPU(t, "no nvidia-smi", "")
}

func checkGPU(t *testing.T, name, want string) {
	t.Helper()
	if got := readGPUProduct(); got != want {
		t.Errorf("%s: product %q, want %q", name, got, want)
	}
	info := localGPU(context.Background())
	if (info != nil) != (want != "") || info != nil && info.ProductName != want {
		t.Errorf("%s: GPU %+v, want %q", name, info, want)
	}
}

func TestTheEngineIsChosenByNumber(t *testing.T) {
	nvidiaSMI(t, rtx4090, "")
	for _, tc := range []struct {
		saved, in string
		want      engine.Kind
	}{
		{"", "1\n", engine.KindVLLM},
		{"", "2\n", engine.KindLlamaCpp},
		{"", "\n", engine.KindVLLM},
		{"llama_cpp", "\n", engine.KindLlamaCpp},
		{"", "3\n", ""},
	} {
		cfg := &config.Config{}
		cfg.Provider.Engine = tc.saved
		var out bytes.Buffer
		got, err := applyEngine(cfg, Options{}, Streams{In: strings.NewReader(tc.in), Out: &out})
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("saved %q, answer %q: %q, %v; want %q", tc.saved, tc.in, got, err, tc.want)
		}
		if !strings.HasPrefix(out.String(), "Inference engine:\n  1) vLLM\n  2) llama.cpp\n") {
			t.Errorf("shown %q", out.String())
		}
	}
	t.Setenv("PATH", t.TempDir())
	var out bytes.Buffer
	_, err := applyEngine(&config.Config{}, Options{}, Streams{In: strings.NewReader("1\n"), Out: &out})
	if err == nil || !strings.Contains(err.Error(), "no engines available") || strings.Count(out.String(), "unavailable: ") != 2 {
		t.Errorf("without a GPU: %v after\n%s", err, out.String())
	}
}

// terminal is a pseudo-terminal 40 columns wide: what is written to it is
// read from screen.
func terminal(t *testing.T) (tty, screen *os.File) {
	t.Helper()
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	screen = open("/dev/ptmx")
	fd := int(screen.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty = open("/dev/pts/" + strconv.Itoa(n))
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 40}); err != nil {
		t.Fatal(err)
	}
	return tty, screen
}

func TestATerminalIsRecognisedWithItsWidth(t *testing.T) {
	tty, _ := terminal(t)
	if !isTTY(tty) || !interactiveReader(tty) || !writerIsTTY(tty) {
		t.Error("a terminal is not recognised")
	}
	if got := termWidth(tty); got != 40 {
		t.Errorf("width %d, want 40", got)
	}
}

// On a terminal the spinner turns on one line, cut to its width, and clears
// it when the work is done.
func TestTheSpinnerTurnsOnOneLineAndClearsIt(t *testing.T) {
	tty, screen := terminal(t)
	const long = "Waiting for a model with a name that is too long for this terminal"
	draw := func(frame string) string { return "\r\033[K" + frame + " " + long[:37] }
	want := draw("⠋") + draw("⠙") + draw("⠹")
	got := make([]byte, len(want))
	if err := SpinWhile(tty, long, func() error {
		// The work lasts until the third frame is drawn, 160 ms in.
		drawn := make(chan error, 1)
		go func() { _, err := io.ReadFull(screen, got); drawn <- err }()
		select {
		case err := <-drawn:
			return err
		case <-time.After(4 * time.Second):
			return errors.New("three frames were not drawn")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("drew %q, want %q", got, want)
	}
	rest := make([]byte, 4096)
	n, err := screen.Read(rest)
	if err != nil || !strings.HasSuffix(string(rest[:n]), "\r\033[K") {
		t.Errorf("ended with %q, %v; want the line cleared", rest[:n], err)
	}
}
