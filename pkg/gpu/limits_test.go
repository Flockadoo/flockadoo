package gpu

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A sensor that reads zero has not reported: the next one is used.
func TestAZeroReadingIsSkipped(t *testing.T) {
	if got := firstUnitValue("N/A", "", "0.00 W", "30.50 W"); got != 30.5 {
		t.Errorf("got %v, want 30.5", got)
	}
	if got := firstUnitValue("N/A", "0 W"); got != 0 {
		t.Errorf("got %v, want 0: nothing was reported", got)
	}
}

func TestAGPUIsBusyAboveTwentyPercent(t *testing.T) {
	for util, busy := range map[string]bool{"20 %": false, "21 %": true} {
		doc := strings.Replace(string(nvidiaDoc("NVIDIA A100", "40960 MiB", "0 MiB", "40960 MiB")), "0 %", util, 1)
		info, err := parseNvidiaSMI([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if info.IsBusy != busy {
			t.Errorf("at %s busy is %v, want %v", util, info.IsBusy, busy)
		}
	}
}

// A monitor with no cache time set caches for a second, and asks again when
// the second is over.
func TestAResultIsCachedForASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queries := 0
		m := testMonitor(0, func() (*GPUInfo, error) {
			queries++
			return &GPUInfo{}, nil
		})
		for _, step := range []struct {
			wait time.Duration
			want int
		}{{0, 1}, {time.Second - 1, 1}, {1, 2}} {
			time.Sleep(step.wait)
			if _, err := m.GetGPUInfo(t.Context()); err != nil {
				t.Fatal(err)
			}
			if queries != step.want {
				t.Errorf("after another %v: %d queries, want %d", step.wait, queries, step.want)
			}
		}
	})
}
