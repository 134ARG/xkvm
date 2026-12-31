package kvm

import "sync"

// One USB gadget, one owner. Hold the read side through a single input
// operation, never through a macro delay, video RPC, or network response.
var sessionInputMu sync.RWMutex

func (s *Session) beginInput() bool {
	sessionInputMu.RLock()
	if s != nil && getCurrentSession() == s {
		return true
	}
	sessionInputMu.RUnlock()
	return false
}

func (s *Session) endInput() { sessionInputMu.RUnlock() }

// Caller holds sessionInputMu exclusively, so no write from the old owner
// can follow these releases, or race the first input from the new owner.
func (s *Session) retireInputLocked() {
	s.cancelMacro()
	if gadget != nil && gadget.IsInitialized() {
		if err := gadget.ReleaseHeldInput(); err != nil {
			usbLogger.Warn().Err(err).Msg("failed to release session input")
		}
	}
}

// Caller holds sessionMu. Wait for any in-flight USB write before publishing.
func setInputOwner(next *Session) {
	sessionInputMu.Lock()
	defer sessionInputMu.Unlock()
	if old := getCurrentSession(); old != nil {
		old.retireInputLocked()
	}
	currentSessionPtr.Store(next)
}

func (s *Session) cancelMacro() {
	s.macroMu.Lock()
	defer s.macroMu.Unlock()
	if s.macroCancel != nil {
		s.macroCancel()
	}
}
