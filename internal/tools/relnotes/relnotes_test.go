package main

import (
	"strings"
	"testing"
)

const changelog = `# Changelog

## [0.51.0] - 2026-12-08

- flock leave.

## [0.50.1] - 2026-12-05

- Winglink v0.0.7.
- Second line.

## [0.5.1] - 2026-01-01

- Very old.
`

// A release's notes are its own entry: not the entries before or after it.
func TestNotesAreOnlyThatVersionsEntry(t *testing.T) {
	got, err := notes(changelog, "0.50.1")
	if err != nil {
		t.Fatal(err)
	}
	if want := "- Winglink v0.0.7.\n- Second line.\n"; got != want {
		t.Errorf("notes = %q, want %q", got, want)
	}
}

func TestTheLastEntryEndsAtTheEndOfTheFile(t *testing.T) {
	got, err := notes(changelog, "0.5.1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "- Very old.\n" {
		t.Errorf("notes = %q", got)
	}
}

// (negative) A version with no entry stops the release, so a release never
// goes out with another version's notes, as v0.51.0 did.
func TestAVersionWithNoEntryIsAnError(t *testing.T) {
	for _, v := range []string{"0.51.1", "0.50", "0.50.1.0"} {
		if got, err := notes(changelog, v); err == nil {
			t.Errorf("%s: notes = %q, want an error", v, got)
		}
	}
}

// (negative) An entry with a heading and nothing under it is missing too.
func TestAnEmptyEntryIsAnError(t *testing.T) {
	if _, err := notes("## [1.0.0] - 2026-12-08\n\n## [0.9.0] - x\n\n- y\n", "1.0.0"); err == nil || !strings.Contains(err.Error(), "1.0.0") {
		t.Errorf("err = %v, want an error naming 1.0.0", err)
	}
}
