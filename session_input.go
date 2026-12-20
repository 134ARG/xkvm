package kvm

import (
	"context"
	"sync"
)

// One USB gadget, one owner. Hold the read side through a single input
// operation, never through a macro delay, video RPC, or network response.
var sessionInputMu sync.RWMutex

func (s *Session) beginInput() bool {
	sessionInputMu.RLock()
	if s != nil && getCurrentSession() == s && !s.inputClosed {
		return true
	}
	sessionInputMu.RUnlock()
	return false
}

func (s *Session) endInput() { sessionInputMu.RUnlock() }

// Caller holds sessionInputMu exclusively, so no write from the old owner
// can follow these releases, or race the first input from the new owner.
func (s *Session) retireInputLocked() {
	s.inputClosed = true
	s.cancelMacro()
	if gadget != nil && gadget.IsInitialized() {
		if err := gadget.ReleaseHeldInput(); err != nil {
			usbLogger.Warn().Err(err).Msg("failed to release session input")
		}
	}
}

func (s *Session) takeInput() (*Session, error) {
	sessionInputMu.Lock()
	defer sessionInputMu.Unlock()
	if s.inputClosed {
		return nil, context.Canceled
	}
	old := getCurrentSession()
	if old != nil && old != s {
		old.retireInputLocked()
	}
	currentSessionPtr.Store(s)
	return old, nil
}

func (s *Session) closeInput() {
	sessionInputMu.Lock()
	defer sessionInputMu.Unlock()
	s.inputClosed = true
	if getCurrentSession() == s {
		s.retireInputLocked()
		currentSessionPtr.Store(nil)
	}
}

func (s *Session) cancelMacro() {
	s.macroMu.Lock()
	defer s.macroMu.Unlock()
	if s.macroCancel != nil {
		s.macroCancel()
	}
}
