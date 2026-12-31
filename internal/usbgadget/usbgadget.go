// Package usbgadget provides a high-level interface to manage USB gadgets
// THIS PACKAGE IS FOR INTERNAL USE ONLY AND ITS API MAY CHANGE WITHOUT NOTICE
package usbgadget

import (
	"errors"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
)

// Devices is a struct that represents the USB devices that can be enabled on a USB gadget.
type Devices struct {
	AbsoluteMouse bool `json:"absolute_mouse"`
	RelativeMouse bool `json:"relative_mouse"`
	Keyboard      bool `json:"keyboard"`
	MassStorage   bool `json:"mass_storage"`
}

// Config is a struct that represents the customizations for a USB gadget.
type Config struct {
	VendorId     string `json:"vendor_id"`
	ProductId    string `json:"product_id"`
	SerialNumber string `json:"serial_number"`
	Manufacturer string `json:"manufacturer"`
	Product      string `json:"product"`
}

type KeysDownState struct {
	Modifier byte      `json:"modifier"`
	Keys     ByteSlice `json:"keys"`
}

// HostMetricsHandler consumes a complete USB JSON line synchronously, or nil
// on disconnect. A nonzero return value requests a matching acknowledgement.
type HostMetricsHandler func([]byte) uint64

// UsbGadget is a struct that represents a USB gadget.
type UsbGadget struct {
	metrics       HostMetricsHandler
	closeMetrics  func() error
	name          string
	udc           string
	kvmGadgetPath string
	configC1Path  string

	// Lifecycle operations, including LUN changes and config rollback, are
	// serialized by the application. Input observes readiness without the lifecycle lock.
	phase       atomic.Uint32
	enabled     bool
	closed      bool
	identity    Config
	lastError   string
	retryAt     time.Time
	backoff     time.Duration
	cancelInput func()

	keyboardWriteHidFile   *os.File
	keyboardLock           sync.Mutex
	absMouseHidFile        *os.File
	absMouseLock           sync.Mutex
	absX, absY             int
	absButtons, relButtons byte
	relMouseHidFile        *os.File
	relMouseLock           sync.Mutex

	keyboardState byte          // keyboard latched state (NumLock, CapsLock, ScrollLock, Compose, Kana)
	keysDownState KeysDownState // keyboard dynamic state (modifier keys and pressed keys)

	kbdAutoReleaseLock   sync.Mutex
	kbdAutoReleaseTimers map[byte]*time.Timer

	keyboardStateLock   sync.Mutex
	keyboardStateCancel func()

	enabledDevices atomic.Pointer[Devices]

	lastUserInput     time.Time
	lastUserInputLock sync.Mutex

	onKeyboardStateChange *func(state KeyboardState)
	onKeysDownChange      *func(state KeysDownState)
	onKeepAliveReset      *func()

	log *zerolog.Logger

	logSuppressionCounter map[string]int
	logSuppressionLock    sync.Mutex
}

const configFSPath = "/sys/kernel/config"
const gadgetPath = "/sys/kernel/config/usb_gadget"

// New constructs a detached gadget. Register callbacks before the first reconcile.
func New(name string, logger *zerolog.Logger, metrics HostMetricsHandler, cancelInput func()) *UsbGadget {
	u := &UsbGadget{
		name:                  name,
		log:                   logger,
		metrics:               metrics,
		enabled:               true,
		cancelInput:           cancelInput,
		kvmGadgetPath:         path.Join(gadgetPath, name),
		configC1Path:          path.Join(gadgetPath, name, "configs/c.1"),
		keysDownState:         KeysDownState{Keys: make([]byte, hidKeyBufferSize)},
		kbdAutoReleaseTimers:  make(map[byte]*time.Timer),
		lastUserInput:         time.Now(),
		logSuppressionCounter: make(map[string]int),
	}
	u.enabledDevices.Store(&Devices{})
	return u
}

func (u *UsbGadget) Close() error {
	u.closed = true
	u.enabled = false
	u.quiesce()
	if err := u.cleanupStaleGadget(); err != nil {
		return u.fail(err)
	}
	u.phase.Store(Disabled)
	return nil
}

func (u *UsbGadget) cancelAutoReleaseTimers() {
	u.kbdAutoReleaseLock.Lock()
	for key, timer := range u.kbdAutoReleaseTimers {
		if timer != nil {
			timer.Stop()
		}
		delete(u.kbdAutoReleaseTimers, key)
	}
	u.kbdAutoReleaseLock.Unlock()
}

func (u *UsbGadget) clearKeysDownState() {
	clearKeys := make([]byte, hidKeyBufferSize)

	u.keyboardStateLock.Lock()
	changed := u.keysDownState.Modifier != 0
	if !changed {
		for _, key := range u.keysDownState.Keys {
			if key != 0 {
				changed = true
				break
			}
		}
	}
	u.keysDownState = KeysDownState{Modifier: 0, Keys: clearKeys}
	u.keyboardStateLock.Unlock()

	if changed && u.onKeysDownChange != nil {
		(*u.onKeysDownChange)(u.GetKeysDownState())
	}
}

func (u *UsbGadget) releaseHidStateBeforeClose() {
	if u.enabledDevices.Load().Keyboard {
		u.keyboardLock.Lock()
		if u.keyboardWriteHidFile != nil {
			clearKeys := make([]byte, hidKeyBufferSize)
			if _, err := u.writeWithTimeoutDuration(u.keyboardWriteHidFile, append([]byte{0, 0}, clearKeys...), keyboardHidWriteTimeout); err != nil {
				u.log.Warn().Err(err).Msg("failed to release keyboard state before HID close")
			}
		}
		u.keyboardLock.Unlock()
	}

	if u.enabledDevices.Load().AbsoluteMouse {
		u.absMouseLock.Lock()
		if u.absMouseHidFile != nil {
			if _, err := u.writeWithTimeout(u.absMouseHidFile, absoluteReport(u.absX, u.absY, 0)); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				u.log.Warn().Err(err).Msg("failed to release absolute mouse buttons before HID close")
			}
		}
		u.absMouseLock.Unlock()
	}

	if u.enabledDevices.Load().RelativeMouse {
		u.relMouseLock.Lock()
		if u.relMouseHidFile != nil {
			if _, err := u.writeWithTimeout(u.relMouseHidFile, relativeReport(0, 0, 0, 0, 0)); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				u.log.Warn().Err(err).Msg("failed to release relative mouse buttons before HID close")
			}
		}
		u.relMouseLock.Unlock()
	}
}

func (u *UsbGadget) quiesce() {
	u.phase.Store(Reconfiguring)
	if u.cancelInput != nil {
		u.cancelInput()
	}
	if u.keyboardStateCancel != nil {
		u.keyboardStateCancel()
		u.keyboardStateCancel = nil
	}
	u.releaseHidStateBeforeClose()
	u.keyboardLock.Lock()
	u.cancelAutoReleaseTimers()
	u.clearKeysDownState()
	closeFile(&u.keyboardWriteHidFile)
	u.keyboardLock.Unlock()
	u.absMouseLock.Lock()
	u.absButtons = 0
	closeFile(&u.absMouseHidFile)
	u.absMouseLock.Unlock()
	u.relMouseLock.Lock()
	u.relButtons = 0
	closeFile(&u.relMouseHidFile)
	u.relMouseLock.Unlock()
	u.updateKeyboardState(0)
}

func closeFile(file **os.File) {
	if *file != nil {
		_ = (*file).Close()
		*file = nil
	}
}

func (u *UsbGadget) Rebuilding() bool     { return u.phase.Load() == Reconfiguring }
func (u *UsbGadget) IsInitialized() bool  { return u != nil && u.phase.Load() == Ready }
func (u *UsbGadget) IsHidSuspended() bool { return !u.IsInitialized() }
