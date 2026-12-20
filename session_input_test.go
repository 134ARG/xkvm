package kvm

import (
	"context"
	"testing"
	"time"
)

func TestInputHandover(t *testing.T) {
	orig := currentSessionPtr.Swap(nil)
	defer currentSessionPtr.Store(orig)
	old, next := &Session{}, &Session{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old.macroCancel = cancel
	if prev, err := old.takeInput(); err != nil || prev != nil {
		t.Fatal(prev, err)
	}
	if !old.beginInput() {
		t.Fatal("active input rejected")
	}
	started := make(chan struct{})
	swapped := make(chan *Session, 1)
	go func() {
		close(started)
		prev, _ := next.takeInput()
		swapped <- prev
	}()
	<-started
	select {
	case <-swapped:
		old.endInput()
		t.Fatal("new input admitted during old write")
	case <-time.After(10 * time.Millisecond):
	}
	old.endInput()
	select {
	case prev := <-swapped:
		if prev != old || ctx.Err() == nil {
			t.Fatal("previous macro not retired")
		}
	case <-time.After(time.Second):
		t.Fatal("takeover stuck")
	}
	if old.beginInput() {
		old.endInput()
		t.Fatal("accepted late old report")
	}
	old.closeInput()
	if !next.beginInput() {
		t.Fatal("late close retired the wrong session")
	}
	next.endInput()
	next.closeInput()
	if next.beginInput() {
		next.endInput()
		t.Fatal("closed session accepted input")
	}
	if _, err := old.takeInput(); err == nil {
		t.Fatal("re-admitted retired session")
	}
}
