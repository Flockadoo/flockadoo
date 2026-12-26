package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Engine start memory plan, item E3. The client's estimate is approximate, so
// vLLM can still refuse to start for memory. The client recognises vLLM's
// memory refusals in what the engine wrote to its log during this start and
// says what they mean in plain words, with vLLM's numbers.
//
// The fixtures are lines the R1 runs wrote (2026-11-24), copied, not written:
// peipei (GB10, vLLM 0.34.0, bge-m3 at vLLM's default memory share) and the
// macmini (M4, vLLM Metal 0.33.0, Qwen2.5-3B with an orphan holding 6 GB).
// kvCacheRefusal is the line the R run wrote on the macmini (2026-11-25,
// vLLM Metal 0.33.0, Qwen3-1.7B at --gpu-memory-utilization 0.4), copied from
// its log by bytes (SHA-256 595246be...8f6f). The check that writes it is
// upstream vLLM's, so vLLM on CUDA writes the same line. CUDA out of memory is
// added when a run records it.
const (
	kvCacheRefusal = "(EngineCore pid=11009) ERROR 11-25 16:26:06 [core.py:1584] ValueError: To serve at least one request with the model's max seq len (8192), (0.88 GiB KV cache is needed, which is larger than the available KV cache memory (0.53 GiB). Based on the available memory, the estimated maximum model length is 4992. Try increasing `gpu_memory_utilization` (which also controls CPU memory on the CPU backend) or decreasing `max_model_len` when initializing the engine. See https://docs.vllm.ai/en/latest/configuration/conserving_memory/ for more details."
	peipeiRefusal  = "(EngineCore pid=2132371) ERROR 11-24 09:15:32 [core.py:1757] ValueError: Free memory on device cuda:0 (105.25/121.86 GiB) on startup is less than desired GPU memory utilization (0.92, 112.11 GiB). Decrease GPU memory utilization or reduce GPU memory used by other processes."
	macminiRefusal = "(EngineCore pid=309) ERROR 11-24 10:11:13 [core.py:1584] RuntimeError: [METAL] Command buffer execution failed: Insufficient Memory (00000008:kIOGPUCommandBufferCallbackErrorOutOfMemory)."
)

func TestVLLMsMemoryShareRefusalIsExplained(t *testing.T) {
	msg, ok := memoryRefusal("starting\n" + peipeiRefusal + "\nmore output\n")
	if !ok {
		t.Fatal("the refusal was not recognised")
	}
	for _, want := range []string{"112.11 GiB", "0.92", "121.86 GiB", "105.25 GiB", "Close programs"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not say %q", msg, want)
		}
	}
}

func TestMetalOutOfMemoryIsExplained(t *testing.T) {
	msg, ok := memoryRefusal(macminiRefusal + "\n")
	if !ok {
		t.Fatal("the refusal was not recognised")
	}
	for _, want := range []string{"ran out of memory", "Mac", "Close other programs", "smaller model"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not say %q", msg, want)
		}
	}
	// A context below the catalog's max_model_len fails verification.
	if strings.Contains(msg, "context") {
		t.Errorf("%q advises a shorter context, which fails verification", msg)
	}
}

// A KV cache too small for one request at the model's context: the model
// loaded, and the memory left for the KV cache does not hold one request.
func TestAKVCacheTooSmallForOneRequestIsExplained(t *testing.T) {
	msg, ok := memoryRefusal("loading\n" + kvCacheRefusal + "\nTraceback\n")
	if !ok {
		t.Fatal("the refusal was not recognised")
	}
	for _, want := range []string{"0.88 GiB", "0.53 GiB", "8,192", "Close other programs", "smaller model"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not say %q", msg, want)
		}
	}
	// vLLM suggests decreasing max_model_len and offers a shorter maximum; a
	// context below the catalog's max_model_len fails verification.
	for _, advice := range []string{"max_model_len", "4992", "4,992", "shorter", "lower the context", "decreas"} {
		if strings.Contains(msg, advice) {
			t.Errorf("%q passes on vLLM's advice %q, which fails verification", msg, advice)
		}
	}
}

func TestAKVCacheRefusalIsANotEnoughMemoryStartFailure(t *testing.T) {
	log := filepath.Join(t.TempDir(), "engine.log")
	if err := os.WriteFile(log, []byte("loading\n"+kvCacheRefusal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ExplainStartFailure(errors.New("engine exited"), log, 0)
	if !errors.Is(got, ErrNotEnoughMemory) || !strings.Contains(got.Error(), "0.88 GiB") {
		t.Errorf("ExplainStartFailure = %v, want the KV cache refusal in plain words", got)
	}
}

// Negative: a log without a memory refusal is not called a memory problem.
func TestOtherFailuresAreNotMemory(t *testing.T) {
	for _, log := range []string{"", "the engine exited for another reason\n", "memory\nGiB\n"} {
		if msg, ok := memoryRefusal(log); ok {
			t.Errorf("memoryRefusal(%q) = %q", log, msg)
		}
	}
}

func TestOnlyWhatThisStartWroteCounts(t *testing.T) {
	log := filepath.Join(t.TempDir(), "engine.log")
	// An earlier start's refusal is already in the log.
	if err := os.WriteFile(log, []byte(peipeiRefusal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	offset := LogOffset(log)
	if offset != int64(len(peipeiRefusal)+1) {
		t.Fatalf("LogOffset = %d, want the log's size", offset)
	}
	appendLog := func(line string) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(line + "\n")
		_ = f.Close()
	}
	appendLog("the engine exited for another reason")

	failed := errors.New("engine exited")
	if got := ExplainStartFailure(failed, log, offset); !errors.Is(got, failed) || errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("ExplainStartFailure = %v, want the original error: the refusal is from an earlier start", got)
	}

	appendLog(macminiRefusal)
	got := ExplainStartFailure(failed, log, offset)
	if !errors.Is(got, ErrNotEnoughMemory) || !strings.Contains(got.Error(), "ran out of memory") {
		t.Errorf("ExplainStartFailure = %v, want the memory refusal", got)
	}
}

// A log that does not exist yet has size 0, and explains nothing.
func TestAMissingLogExplainsNothing(t *testing.T) {
	log := filepath.Join(t.TempDir(), "none.log")
	if got := LogOffset(log); got != 0 {
		t.Errorf("LogOffset = %d, want 0", got)
	}
	failed := errors.New("engine exited")
	if got := ExplainStartFailure(failed, log, 0); !errors.Is(got, failed) || errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("ExplainStartFailure = %v, want the original error", got)
	}
}

// An engine that wrote nothing is not blamed on the refusal of an earlier one.
func TestAStartThatWroteNothingIsNotExplained(t *testing.T) {
	log := filepath.Join(t.TempDir(), "engine.log")
	if err := os.WriteFile(log, []byte(peipeiRefusal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ExplainStartFailure(errors.New("engine exited"), log, LogOffset(log)); errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("ExplainStartFailure = %v, want the original error", got)
	}
}

// A long log is read from its last 4 MiB, and never from before this start.
func TestOnlyTheTailOfThisStartIsRead(t *testing.T) {
	const filler = 5 << 20
	failed := errors.New("engine exited")
	write := func(parts ...string) string {
		log := filepath.Join(t.TempDir(), "engine.log")
		if err := os.WriteFile(log, []byte(strings.Join(parts, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		return log
	}
	long := strings.Repeat("x", filler)

	if got := ExplainStartFailure(failed, write(long, peipeiRefusal), 0); !errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("a refusal after 5 MiB of output: %v, want it explained", got)
	}
	earlier := int64(filler + 1 + len(peipeiRefusal))
	if got := ExplainStartFailure(failed, write(long, peipeiRefusal, "another reason"), earlier); errors.Is(got, ErrNotEnoughMemory) {
		t.Errorf("an earlier start's refusal in a long log was blamed: %v", got)
	}
}

func TestThousandsAreGrouped(t *testing.T) {
	for in, want := range map[string]string{"512": "512", "8192": "8,192", "131072": "131,072", "1048576": "1,048,576"} {
		if got := groupThousands(in); got != want {
			t.Errorf("groupThousands(%s) = %s, want %s", in, got, want)
		}
	}
}
