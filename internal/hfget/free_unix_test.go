//go:build !windows

package hfget

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// The free space is in bytes: df says about the same. Within a factor of two,
// because other programs use the disk meanwhile.
func TestFreeBytesAgreesWithDF(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.CommandContext(t.Context(), "df", "-Pk", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		t.Fatalf("df printed %q", out)
	}
	kb, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	got, err := FreeBytes(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := kb * 1024; got < want/2 || got > want*2 {
		t.Errorf("FreeBytes = %d, df says %d", got, want)
	}
}
