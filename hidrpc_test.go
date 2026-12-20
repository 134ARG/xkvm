package kvm

import "testing"

func TestReliableMouseButtons(t *testing.T) {
	var s Session
	const motion = "hidrpc-unreliable-ordered"
	s.hidVersion.Store(1)
	if !s.acceptsPointer(motion, 1) {
		t.Fatal("v1 has no reliable transitions")
	}
	s.hidVersion.Store(2)
	if !s.acceptsPointer("hidrpc", 1) || s.acceptsPointer(motion, 1) {
		t.Fatal("only the reliable channel can press")
	}
	s.absButtons = 1
	if !s.acceptsPointer(motion, 1) || s.acceptsPointer(motion, 0) {
		t.Fatal("late motion could release a drag")
	}
	if !s.acceptsPointer("hidrpc", 0) {
		t.Fatal("reliable release rejected")
	}
	s.absButtons = 0
	if s.acceptsPointer(motion, 1) {
		t.Fatal("late motion could re-press a button")
	}
}
