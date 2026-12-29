package usbgadget

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/rs/xid"
	"github.com/rs/zerolog"
)

var keyboardConfig = gadgetConfigItem{
	order:      1000,
	device:     "hid.usb0",
	path:       []string{"functions", "hid.usb0"},
	configPath: []string{"hid.usb0"},
	attrs: gadgetAttributes{
		"protocol":        "1",
		"subclass":        "1",
		"report_length":   "8",
		"no_out_endpoint": "0",
	},
	reportDesc: keyboardReportDesc,
}

// Source: https://www.kernel.org/doc/Documentation/usb/gadget_hid.txt
// Note: Original kernel doc used 0x65 (101 keys) for both LOGICAL_MAXIMUM and USAGE_MAXIMUM,
// but we use 0xff to support international keys like RO (0x87), Yen (0x89), Henkan (0x8a), Muhenkan (0x8b), etc.
var keyboardReportDesc = []byte{
	0x05, 0x01, /* USAGE_PAGE (Generic Desktop)	          */
	0x09, 0x06, /* USAGE (Keyboard)                       */
	0xa1, 0x01, /* COLLECTION (Application)               */
	0x05, 0x07, /*   USAGE_PAGE (Keyboard)                */
	0x19, 0xe0, /*   USAGE_MINIMUM (Keyboard LeftControl) */
	0x29, 0xe7, /*   USAGE_MAXIMUM (Keyboard Right GUI)   */
	0x15, 0x00, /*   LOGICAL_MINIMUM (0)                  */
	0x25, 0x01, /*   LOGICAL_MAXIMUM (1)                  */
	0x75, 0x01, /*   REPORT_SIZE (1)                      */
	0x95, 0x08, /*   REPORT_COUNT (8)                     */
	0x81, 0x02, /*   INPUT (Data,Var,Abs)                 */
	0x95, 0x01, /*   REPORT_COUNT (1)                     */
	0x75, 0x08, /*   REPORT_SIZE (8)                      */
	0x81, 0x03, /*   INPUT (Cnst,Var,Abs)                 */
	0x95, 0x05, /*   REPORT_COUNT (5)                     */
	0x75, 0x01, /*   REPORT_SIZE (1)                      */

	0x05, 0x08, /*   USAGE_PAGE (LEDs)                    */
	0x19, 0x01, /*   USAGE_MINIMUM (Num Lock)             */
	0x29, 0x05, /*   USAGE_MAXIMUM (Kana)                 */
	0x91, 0x02, /*   OUTPUT (Data,Var,Abs)                */
	0x95, 0x01, /*   REPORT_COUNT (1)                     */
	0x75, 0x03, /*   REPORT_SIZE (3)                      */
	0x91, 0x03, /*   OUTPUT (Cnst,Var,Abs)                */
	0x95, 0x06, /*   REPORT_COUNT (6)                     */
	0x75, 0x08, /*   REPORT_SIZE (8)                      */
	0x15, 0x00, /*   LOGICAL_MINIMUM (0)                  */
	0x26, 0xff, 0x00, /*   LOGICAL_MAXIMUM (255)                */
	0x05, 0x07, /*   USAGE_PAGE (Keyboard)                */
	0x19, 0x00, /*   USAGE_MINIMUM (Reserved)             */
	0x2a, 0xff, 0x00, /*   USAGE_MAXIMUM (Keyboard Application) */
	0x81, 0x00, /*   INPUT (Data,Ary,Abs)                 */
	0xc0, /* END_COLLECTION                         */
}

const (
	hidReadBufferSize = 8
	hidKeyBufferSize  = 6
	hidErrorRollOver  = 0x01
	// https://www.usb.org/sites/default/files/documents/hid1_11.pdf
	// https://www.usb.org/sites/default/files/hut1_2.pdf
	KeyboardLedMaskNumLock    = 1 << 0
	KeyboardLedMaskCapsLock   = 1 << 1
	KeyboardLedMaskScrollLock = 1 << 2
	KeyboardLedMaskCompose    = 1 << 3
	KeyboardLedMaskKana       = 1 << 4
	// power on/off LED is 5
	KeyboardLedMaskShift  = 1 << 6
	ValidKeyboardLedMasks = KeyboardLedMaskNumLock | KeyboardLedMaskCapsLock | KeyboardLedMaskScrollLock | KeyboardLedMaskCompose | KeyboardLedMaskKana | KeyboardLedMaskShift
)

// Synchronization between LED states and CAPS LOCK, NUM LOCK, SCROLL LOCK,
// COMPOSE, and KANA events is maintained by the host and NOT the keyboard. If
// using the keyboard descriptor in Appendix B, LED states are set by sending a
// 5-bit absolute report to the keyboard via a Set_Report(Output) request.
type KeyboardState struct {
	NumLock    bool `json:"num_lock"`
	CapsLock   bool `json:"caps_lock"`
	ScrollLock bool `json:"scroll_lock"`
	Compose    bool `json:"compose"`
	Kana       bool `json:"kana"`
	Shift      bool `json:"shift"` // This is not part of the main USB HID spec
	raw        byte
}

// Byte returns the raw byte representation of the keyboard state.
func (k *KeyboardState) Byte() byte {
	return k.raw
}

func getKeyboardState(b byte) KeyboardState {
	// should we check if it's the correct usage page?
	return KeyboardState{
		NumLock:    b&KeyboardLedMaskNumLock != 0,
		CapsLock:   b&KeyboardLedMaskCapsLock != 0,
		ScrollLock: b&KeyboardLedMaskScrollLock != 0,
		Compose:    b&KeyboardLedMaskCompose != 0,
		Kana:       b&KeyboardLedMaskKana != 0,
		Shift:      b&KeyboardLedMaskShift != 0,
		raw:        b,
	}
}

func (u *UsbGadget) updateKeyboardState(state byte) {
	u.keyboardStateLock.Lock()

	if state&^ValidKeyboardLedMasks != 0 {
		u.keyboardStateLock.Unlock()
		u.log.Warn().Uint8("state", state).Msg("ignoring invalid bits")
		return
	}

	if u.keyboardState == state {
		u.keyboardStateLock.Unlock()
		return
	}
	u.log.Trace().Uint8("old", u.keyboardState).Uint8("new", state).Msg("keyboardState updated")
	u.keyboardState = state
	u.keyboardStateLock.Unlock()

	// Invoke the callback without holding the lock, matching how onKeysDownChange
	// is dispatched, so a slow/re-entrant consumer can't stall state updates.
	if u.onKeyboardStateChange != nil {
		(*u.onKeyboardStateChange)(getKeyboardState(state))
	}
}

func (u *UsbGadget) SetOnKeyboardStateChange(f func(state KeyboardState)) {
	u.onKeyboardStateChange = &f
}

func (u *UsbGadget) GetKeyboardState() KeyboardState {
	u.keyboardStateLock.Lock()
	defer u.keyboardStateLock.Unlock()

	return getKeyboardState(u.keyboardState)
}

func (u *UsbGadget) GetKeysDownState() KeysDownState {
	u.keyboardStateLock.Lock()
	defer u.keyboardStateLock.Unlock()

	return u.keysDownState
}

func (u *UsbGadget) SetOnKeysDownChange(f func(state KeysDownState)) {
	u.onKeysDownChange = &f
}

func (u *UsbGadget) SetOnKeepAliveReset(f func()) {
	u.onKeepAliveReset = &f
}

// DefaultAutoReleaseDuration is the default duration for auto-release of a key.
const DefaultAutoReleaseDuration = 100 * time.Millisecond

func (u *UsbGadget) scheduleAutoRelease(key byte) {
	u.kbdAutoReleaseLock.Lock()
	defer unlockWithLog(&u.kbdAutoReleaseLock, u.log, "autoRelease scheduled")

	if u.kbdAutoReleaseTimers[key] != nil {
		u.kbdAutoReleaseTimers[key].Stop()
	}

	// A callback may already be queued when a session retires. Check timer
	// identity under the same lock as release and the subsequent key press.
	var timer *time.Timer
	timer = time.AfterFunc(DefaultAutoReleaseDuration, func() {
		u.keyboardLock.Lock()
		defer u.keyboardLock.Unlock()
		u.kbdAutoReleaseLock.Lock()
		current := u.kbdAutoReleaseTimers[key] == timer
		if current {
			delete(u.kbdAutoReleaseTimers, key)
		}
		u.kbdAutoReleaseLock.Unlock()
		if !current || u.IsHidSuspended() {
			return
		}
		u.performAutoRelease(key)
	})
	u.kbdAutoReleaseTimers[key] = timer
}

func (u *UsbGadget) cancelAutoRelease(key byte) {
	u.kbdAutoReleaseLock.Lock()
	defer unlockWithLog(&u.kbdAutoReleaseLock, u.log, "autoRelease cancelled")

	if timer := u.kbdAutoReleaseTimers[key]; timer != nil {
		timer.Stop()
		u.kbdAutoReleaseTimers[key] = nil
		delete(u.kbdAutoReleaseTimers, key)

		// Reset keep-alive timing when key is released
		if u.onKeepAliveReset != nil {
			(*u.onKeepAliveReset)()
		}
	}
}

func (u *UsbGadget) DelayAutoReleaseWithDuration(resetDuration time.Duration) {
	u.kbdAutoReleaseLock.Lock()
	defer unlockWithLog(&u.kbdAutoReleaseLock, u.log, "autoRelease delayed")

	u.log.Debug().Dur("reset_duration", resetDuration).Msg("delaying auto-release with dynamic duration")

	for _, timer := range u.kbdAutoReleaseTimers {
		if timer != nil {
			timer.Reset(resetDuration)
		}
	}
}

// Caller holds keyboardLock.
func (u *UsbGadget) performAutoRelease(key byte) {
	// Skip if already released
	state := u.GetKeysDownState()
	alreadyReleased := true

	for i := range state.Keys {
		if state.Keys[i] == key {
			alreadyReleased = false
			break
		}
	}

	if alreadyReleased {
		return
	}

	if _, err := u.keypressReportLocked(key, false); err != nil {
		u.log.Warn().Uint8("key", key).Msg("failed to release key")
	}
}

func (u *UsbGadget) listenKeyboardEvents(ctx context.Context) {
	var path string
	if u.keyboardReadHidFile != nil {
		path = u.keyboardReadHidFile.Name()
	}
	l := u.log.With().Str("listener", "keyboardEvents").Str("path", path).Logger()
	l.Trace().Msg("starting")

	go func() {
		buf := make([]byte, hidReadBufferSize)
		for {
			select {
			case <-ctx.Done():
				l.Info().Msg("context done")
				return
			default:
				l.Trace().Msg("reading from keyboard for LED state changes")
				file, err := u.ensureKeyboardReadHidFile()
				if err != nil {
					u.logWithSuppression("keyboardReadHidFileOpen", 100, &l, err, "failed to open keyboard LED reader")
					time.Sleep(time.Second)
					continue
				}
				u.resetLogSuppressionCounter("keyboardReadHidFileOpen")

				n, err := file.Read(buf)
				if err != nil {
					select {
					case <-ctx.Done():
						return
					default:
					}
					u.closeKeyboardReadHidFile(file)
					u.logWithSuppression("keyboardReadHidFileRead", 100, &l, err, "failed to read keyboard LED state")
					time.Sleep(100 * time.Millisecond)
					continue
				}
				u.resetLogSuppressionCounter("keyboardReadHidFileRead")

				l.Trace().Int("n", n).Uints8("buf", buf).Msg("got data from keyboard")
				if n != 1 {
					l.Trace().Int("n", n).Msg("expected 1 byte, got")
					continue
				}
				u.updateKeyboardState(buf[0])
			}
		}
	}()
}

func (u *UsbGadget) openKeyboardDevice(flags int) (*os.File, error) {
	keyboardHidPath, err := u.hidDevicePath("keyboard")
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(keyboardHidPath, flags, 0666)
	if err == nil || flags == os.O_RDWR {
		return file, err
	}
	return os.OpenFile(keyboardHidPath, os.O_RDWR, 0666)
}

func (u *UsbGadget) openKeyboardWriteHidFileLocked() error {
	if u.keyboardWriteHidFile != nil {
		return nil
	}

	file, err := u.openKeyboardDevice(os.O_WRONLY)
	if err != nil {
		return fmt.Errorf("open keyboard HID for writes: %w", err)
	}
	u.keyboardWriteHidFile = file
	return nil
}

func (u *UsbGadget) openKeyboardReadHidFileLocked() error {
	if u.keyboardReadHidFile != nil {
		return nil
	}

	file, err := u.openKeyboardDevice(os.O_RDONLY)
	if err != nil {
		return fmt.Errorf("open keyboard HID for LED reads: %w", err)
	}
	u.keyboardReadHidFile = file
	return nil
}

func (u *UsbGadget) ensureKeyboardReadHidFile() (*os.File, error) {
	u.keyboardLock.Lock()
	defer u.keyboardLock.Unlock()

	if !u.enabledDevices.Load().Keyboard {
		return nil, fmt.Errorf("keyboard HID device is disabled")
	}
	if err := u.openKeyboardReadHidFileLocked(); err != nil {
		return nil, err
	}
	return u.keyboardReadHidFile, nil
}

func (u *UsbGadget) closeKeyboardReadHidFile(file *os.File) {
	u.keyboardLock.Lock()
	defer u.keyboardLock.Unlock()

	if u.keyboardReadHidFile == file {
		_ = u.keyboardReadHidFile.Close()
		u.keyboardReadHidFile = nil
	}
}

func (u *UsbGadget) StartKeyboardLedListener() {
	u.keyboardLock.Lock()
	defer u.keyboardLock.Unlock()

	if u.keyboardStateCancel != nil {
		u.keyboardStateCancel()
		u.keyboardStateCancel = nil
	}
	if u.keyboardReadHidFile != nil {
		_ = u.keyboardReadHidFile.Close()
		u.keyboardReadHidFile = nil
	}

	if !u.enabledDevices.Load().Keyboard {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	u.keyboardStateCancel = cancel
	u.listenKeyboardEvents(ctx)
}

func (u *UsbGadget) writeKeyboardHidReportLocked(modifier byte, keys []byte) error {
	if !u.enabledDevices.Load().Keyboard {
		return fmt.Errorf("keyboard HID device is disabled")
	}

	if err := u.openKeyboardWriteHidFileLocked(); err != nil {
		return err
	}

	_, err := u.writeWithTimeoutDuration(u.keyboardWriteHidFile, append([]byte{modifier, 0x00}, keys[:hidKeyBufferSize]...), keyboardHidWriteTimeout)
	if err != nil {
		u.logWithSuppression("keyboardWriteHidFile", 100, u.log, err, "failed to write keyboard HID")
		u.keyboardWriteHidFile.Close()
		u.keyboardWriteHidFile = nil
		return err
	}
	u.resetLogSuppressionCounter("keyboardWriteHidFile")

	return nil
}

func (u *UsbGadget) forceKeyboardClearLocked() error {
	if !u.enabledDevices.Load().Keyboard {
		return nil
	}

	clearKeys := make([]byte, hidKeyBufferSize)

	if u.keyboardWriteHidFile != nil {
		_ = u.keyboardWriteHidFile.Close()
		u.keyboardWriteHidFile = nil
	}
	if err := u.openKeyboardWriteHidFileLocked(); err != nil {
		return err
	}
	if _, err := u.writeWithTimeoutDuration(u.keyboardWriteHidFile, append([]byte{0, 0}, clearKeys...), keyboardHidWriteTimeout); err != nil {
		_ = u.keyboardWriteHidFile.Close()
		u.keyboardWriteHidFile = nil
		return err
	}

	u.UpdateKeysDown(0, clearKeys)
	return nil
}

func isClearKeyboardReport(modifier byte, keys []byte) bool {
	if modifier != 0 {
		return false
	}
	for _, key := range keys {
		if key != 0 {
			return false
		}
	}
	return true
}

func (u *UsbGadget) UpdateKeysDown(modifier byte, keys []byte) KeysDownState {
	// if we just reported an error roll over, we should clear the keys
	if keys[0] == hidErrorRollOver {
		for i := range keys {
			keys[i] = 0
		}
	}

	state := KeysDownState{
		Modifier: modifier,
		Keys:     []byte(keys[:]),
	}

	u.keyboardStateLock.Lock()

	if u.keysDownState.Modifier == state.Modifier &&
		bytes.Equal(u.keysDownState.Keys, state.Keys) {
		u.keyboardStateLock.Unlock()
		return state // No change in key down state
	}

	u.keysDownState = state
	u.keyboardStateLock.Unlock()

	if u.onKeysDownChange != nil {
		(*u.onKeysDownChange)(state) // this enques to the outgoing hidrpc queue via usb.go → currentSession.enqueueKeysDownState(...)
	}
	return state
}

func (u *UsbGadget) KeyboardReport(modifier byte, keys []byte) error {
	defer u.resetUserInputTime()

	if len(keys) > hidKeyBufferSize {
		keys = keys[:hidKeyBufferSize]
	}
	if len(keys) < hidKeyBufferSize {
		keys = append(keys, make([]byte, hidKeyBufferSize-len(keys))...)
	}

	u.keyboardLock.Lock()
	defer u.keyboardLock.Unlock()

	// Check suspension under the lock the reconfigure path also takes, so a
	// report can't reopen a HID file that CloseHidFiles just closed.
	if u.IsHidSuspended() {
		return nil
	}

	if err := u.writeKeyboardHidReportLocked(modifier, keys); err != nil {
		u.log.Warn().Uint8("modifier", modifier).Uints8("keys", keys).Msg("could not write keyboard report")
		if clearErr := u.forceKeyboardClearLocked(); clearErr != nil {
			return fmt.Errorf("%w; %v", err, clearErr)
		}
		if isClearKeyboardReport(modifier, keys) {
			return nil
		}
		return err
	}

	u.UpdateKeysDown(modifier, keys)
	return nil
}

const (
	// https://www.usb.org/sites/default/files/documents/hut1_2.pdf
	// Dynamic Flags (DV)
	LeftControl  = 0xE0
	LeftShift    = 0xE1
	LeftAlt      = 0xE2
	LeftSuper    = 0xE3 // Left GUI (e.g. Windows key, Apple Command key)
	RightControl = 0xE4
	RightShift   = 0xE5
	RightAlt     = 0xE6
	RightSuper   = 0xE7 // Right GUI (e.g. Windows key, Apple Command key)
)

const (
	// https://www.usb.org/sites/default/files/documents/hid1_11.pdf Appendix C
	ModifierMaskLeftControl  = 0x01
	ModifierMaskRightControl = 0x10
	ModifierMaskLeftShift    = 0x02
	ModifierMaskRightShift   = 0x20
	ModifierMaskLeftAlt      = 0x04
	ModifierMaskRightAlt     = 0x40
	ModifierMaskLeftSuper    = 0x08
	ModifierMaskRightSuper   = 0x80
)

// KeyCodeToMaskMap is a slice of KeyCodeMask for quick lookup
var KeyCodeToMaskMap = map[byte]byte{
	LeftControl:  ModifierMaskLeftControl,
	LeftShift:    ModifierMaskLeftShift,
	LeftAlt:      ModifierMaskLeftAlt,
	LeftSuper:    ModifierMaskLeftSuper,
	RightControl: ModifierMaskRightControl,
	RightShift:   ModifierMaskRightShift,
	RightAlt:     ModifierMaskRightAlt,
	RightSuper:   ModifierMaskRightSuper,
}

func (u *UsbGadget) keypressReportLocked(key byte, press bool) (KeysDownState, error) {
	defer u.resetUserInputTime()

	l := u.log.With().Uint8("key", key).Bool("press", press).Logger()
	if l.GetLevel() <= zerolog.DebugLevel {
		requestID := xid.New()
		l = l.With().Str("requestID", requestID.String()).Logger()
	}

	// IMPORTANT: This code parallels the logic in the kernel's hid-gadget driver
	// for handling key presses and releases. It ensures that the USB gadget
	// behaves similarly to a real USB HID keyboard. This logic is paralleled
	// in the client/browser-side code in useKeyboard.ts so make sure to keep
	// them in sync.
	var state = u.GetKeysDownState()
	l.Trace().Interface("state", state).Msg("got keys down state")

	modifier := state.Modifier
	keys := append([]byte(nil), state.Keys...)

	if mask, exists := KeyCodeToMaskMap[key]; exists {
		// If the key is a modifier key, we update the keyboardModifier state
		// by setting or clearing the corresponding bit in the modifier byte.
		// This allows us to track the state of dynamic modifier keys like
		// Shift, Control, Alt, and Super.
		if press {
			modifier |= mask
		} else {
			modifier &^= mask
		}
	} else {
		// handle other keys that are not modifier keys by placing or removing them
		// from the key buffer since the buffer tracks currently pressed keys
		overrun := true
		for i := range hidKeyBufferSize {
			// If we find the key in the buffer the buffer, we either remove it (if press is false)
			// or do nothing (if down is true) because the buffer tracks currently pressed keys
			// and if we find a zero byte, we can place the key there (if press is true)
			if keys[i] == key || keys[i] == 0 {
				if press {
					keys[i] = key // overwrites the zero byte or the same key if already pressed
				} else {
					// we are releasing the key, remove it from the buffer
					if keys[i] != 0 {
						copy(keys[i:], keys[i+1:])
						keys[hidKeyBufferSize-1] = 0 // Clear the last byte
					}
				}
				overrun = false // We found a slot for the key
				break
			}
		}

		// If we reach here it means we didn't find an empty slot or the key in the buffer
		if overrun {
			if press {
				l.Error().Msg("keyboard buffer overflow, key not added")
				// Fill all key slots with ErrorRollOver (0x01) to indicate overflow
				for i := range keys {
					keys[i] = hidErrorRollOver
				}
			} else {
				// If we are releasing a key, and we didn't find it in a slot, who cares?
				l.Warn().Msg("key not found in buffer, nothing to release")
			}
		}
	}

	if err := u.writeKeyboardHidReportLocked(modifier, keys); err != nil {
		if clearErr := u.forceKeyboardClearLocked(); clearErr != nil {
			return state, fmt.Errorf("%w; %v", err, clearErr)
		}
		if press {
			return u.GetKeysDownState(), err
		}
		return u.GetKeysDownState(), nil
	}
	return u.UpdateKeysDown(modifier, keys), nil
}

func (u *UsbGadget) KeypressReport(key byte, press bool) error {
	u.keyboardLock.Lock()
	if u.IsHidSuspended() {
		u.keyboardLock.Unlock()
		return nil
	}
	state, err := u.keypressReportLocked(key, press)
	u.keyboardLock.Unlock()

	if err != nil {
		u.log.Warn().Uint8("key", key).Bool("press", press).Msg("failed to report key")
		if !press {
			u.cancelAutoRelease(key)
		}
		return err
	}
	isRolledOver := state.Keys[0] == hidErrorRollOver

	if isRolledOver {
		u.cancelAutoRelease(key)
	} else if press {
		u.scheduleAutoRelease(key)
	} else {
		u.cancelAutoRelease(key)
	}

	return err
}
