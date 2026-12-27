package server

import (
	"testing"
	"testing/synctest"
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

// A conversation counts as served here for fifteen minutes, that instant
// included.
func TestASessionIsRememberedForFifteenMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{}
		s.setActiveSession("a")
		time.Sleep(15 * time.Minute)
		if !s.isActiveSession("a") {
			t.Error("forgotten at fifteen minutes")
		}
		time.Sleep(time.Nanosecond)
		if s.isActiveSession("a") {
			t.Error("still remembered after fifteen minutes")
		}
	})
}

// Expired conversations are cleared out once a minute has passed since the
// last time, so the list does not grow for ever. Live ones stay.
func TestOldSessionsAreClearedAfterAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{}
		s.setActiveSession("live")
		s.sessions["old"] = time.Now().Add(-2 * sessionMemory)
		time.Sleep(time.Minute - time.Nanosecond)
		s.setActiveSession("b")
		if _, kept := s.sessions["old"]; !kept {
			t.Error("cleared before a minute had passed")
		}
		time.Sleep(time.Nanosecond)
		s.setActiveSession("b")
		if _, kept := s.sessions["old"]; kept {
			t.Error("an expired session is still in the list after a minute")
		}
		if !s.isActiveSession("live") || !s.isActiveSession("b") {
			t.Error("a live session was cleared")
		}
	})
}
