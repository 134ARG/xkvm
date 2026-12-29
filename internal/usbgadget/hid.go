package usbgadget

import (
	"errors"
	"os"
	"time"
)

func (u *UsbGadget) resetUserInputTime() {
	u.lastUserInputLock.Lock()
	u.lastUserInput = time.Now()
	u.lastUserInputLock.Unlock()
}

func (u *UsbGadget) GetLastUserInputTime() time.Time {
	u.lastUserInputLock.Lock()
	defer u.lastUserInputLock.Unlock()
	return u.lastUserInput
}

// A full endpoint drops a report. Do not record the new button state until
// the host accepts it, in particular when it drops a button release.
func mouseWriteError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return nil
	}
	return err
}

// Scroll on a single interface. Report 2 has no buttons; a relative-only
// gadget must repeat its held buttons to avoid ending a drag.
func (u *UsbGadget) WheelReport(y, x int8) error {
	if y == 0 && x == 0 {
		return nil
	}
	var err error
	if u.enabledDevices.Load().AbsoluteMouse {
		u.absMouseLock.Lock()
		defer u.absMouseLock.Unlock()
		err = u.absMouseWriteHidFile([]byte{2, byte(y), byte(x)})
	} else {
		u.relMouseLock.Lock()
		defer u.relMouseLock.Unlock()
		err = u.relMouseWriteHidFile(relativeReport(0, 0, u.relButtons, y, x))
	}
	u.resetUserInputTime()
	return mouseWriteError(err)
}

// ReleaseHeldInput is called after draining the old session and before
// admitting the next one. Never move the pointer to release a button.
func (u *UsbGadget) ReleaseHeldInput() error {
	var err error
	u.keyboardLock.Lock()
	u.cancelAutoReleaseTimers()
	if u.enabledDevices.Load().Keyboard && !u.IsHidSuspended() {
		state := u.GetKeysDownState()
		if !isClearKeyboardReport(state.Modifier, state.Keys) {
			clearKeys := make([]byte, hidKeyBufferSize)
			if e := u.writeKeyboardHidReportLocked(0, clearKeys); e != nil {
				err = u.forceKeyboardClearLocked()
			} else {
				u.UpdateKeysDown(0, clearKeys)
			}
		}
	}
	u.keyboardLock.Unlock()

	u.absMouseLock.Lock()
	if u.absButtons != 0 {
		if e := u.absMouseWriteHidFile(absoluteReport(u.absX, u.absY, 0)); e != nil {
			err = errors.Join(err, e)
		} else {
			u.absButtons = 0
		}
	}
	u.absMouseLock.Unlock()
	u.relMouseLock.Lock()
	if u.relButtons != 0 {
		if e := u.relMouseWriteHidFile(relativeReport(0, 0, 0, 0, 0)); e != nil {
			err = errors.Join(err, e)
		} else {
			u.relButtons = 0
		}
	}
	u.relMouseLock.Unlock()
	return err
}
