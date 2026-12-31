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
	setInputOwner(old)
	if !old.beginInput() {
		t.Fatal("active input rejected")
	}
	started := make(chan struct{})
	swapped := make(chan struct{})
	go func() {
		close(started)
		setInputOwner(next)
		close(swapped)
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
	case <-swapped:
		if getCurrentSession() != next || ctx.Err() == nil {
			t.Fatal("previous macro not retired")
		}
	case <-time.After(time.Second):
		t.Fatal("takeover stuck")
	}
	if old.beginInput() {
		old.endInput()
		t.Fatal("accepted late old report")
	}
	if !next.beginInput() {
		t.Fatal("new session cannot send input")
	}
	next.endInput()
	setInputOwner(nil)
	if next.beginInput() {
		next.endInput()
		t.Fatal("closed session accepted input")
	}
}
