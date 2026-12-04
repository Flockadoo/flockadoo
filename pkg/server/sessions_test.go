package server

import (
	"testing"
	"time"
)

// Old conversations are cleared out now and then, not on every request.
func TestOldSessionsAreNotClearedOnEveryRequest(t *testing.T) {
	s := &Server{}
	s.setActiveSession("a")
	s.sessions["old"] = time.Now().Add(-2 * sessionMemory)
	s.setActiveSession("b")
	if _, kept := s.sessions["old"]; !kept {
		t.Error("the whole list was walked again within a minute")
	}
	if s.isActiveSession("old") {
		t.Error("an expired session still counts")
	}
}
