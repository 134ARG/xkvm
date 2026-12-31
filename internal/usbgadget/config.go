package usbgadget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	Disabled uint32 = iota
	Reconfiguring
	Ready
	Faulted
)

type Status struct {
	Phase       string `json:"phase"`
	Enabled     bool   `json:"enabled"`
	Bound       bool   `json:"bound"`
	Host        string `json:"host"`
	Error       string `json:"error,omitempty"`
	Metrics     bool   `json:"metrics"`
	MassStorage bool   `json:"massStorage"`
}

func (u *UsbGadget) Status() Status {
	phase := [...]string{"disabled", "reconfiguring", "ready", "faulted"}[u.phase.Load()]
	bound, err := u.IsUDCBound()
	status := Status{
		Phase:       phase,
		Enabled:     u.enabled,
		Host:        "unknown",
		Bound:       bound,
		Error:       u.lastError,
		MassStorage: bound && u.IsInitialized() && u.enabledDevices.Load().MassStorage,
		Metrics:     u.closeMetrics != nil && bound,
	}
	if err != nil {
		status.Error = err.Error()
	}
	if bound {
		if host, err := readAttr(filepath.Join(udcClass, u.udc, "state")); err == nil {
			status.Host = host
		}
	}
	return status
}

func (u *UsbGadget) fail(err error) error {
	u.lastError = err.Error()
	u.phase.Store(Faulted)
	u.backoff = min(max(time.Second, 2*u.backoff), 30*time.Second)
	u.retryAt = time.Now().Add(u.backoff)
	return err
}

func (u *UsbGadget) publish(phase uint32) {
	u.lastError = ""
	u.backoff = 0
	u.retryAt = time.Time{}
	u.phase.Store(phase)
	if phase == Ready && u.enabledDevices.Load().Keyboard {
		u.startKeyboardLedListener()
	}
}

// The normal switch only changes the gadget's UDC, never the platform driver.
func (u *UsbGadget) SetEnabled(enabled bool, c Config, d Devices) error {
	if u.closed {
		return errors.New("USB gadget closed")
	}
	bound, err := u.boundUDC()
	if err != nil {
		return err
	}
	if enabled && u.IsInitialized() && bound != "" && bound == u.udc {
		return nil
	}
	if !enabled && u.phase.Load() == Disabled && bound == "" && !u.enabled {
		return nil
	}
	if err := u.CheckUnmounted(); err != nil {
		return err
	}
	if enabled {
		if err := c.Validate(d); err != nil {
			return err
		}
	}
	u.enabled = enabled
	if !enabled {
		u.quiesce()
		if err := u.unbind(); err != nil {
			return u.fail(err)
		}
		u.publish(Disabled)
		return nil
	}
	if u.phase.Load() == Disabled && u.identity == c && *u.enabledDevices.Load() == d {
		u.quiesce()
		err := u.bind()
		if err == nil {
			err = u.waitReady(c, d)
		}
		if err == nil {
			u.publish(Ready)
			return nil
		}
		u.log.Warn().Err(err).Msg("existing USB layout unavailable; rebuilding")
	}
	return u.rebuild(c, d)
}

// Configure is also the rollback path: only publish the new layout once
// the binding, function links and device nodes have been read back.
func (u *UsbGadget) Configure(c Config, d Devices) error {
	if u.closed {
		return errors.New("USB gadget closed")
	}
	if err := c.Validate(d); err != nil {
		return err
	}
	if !u.enabled {
		return nil
	}
	if u.IsInitialized() && u.identity == c && *u.enabledDevices.Load() == d {
		return nil
	}
	if err := u.CheckUnmounted(); err != nil {
		return err
	}
	return u.rebuild(c, d)
}

func ensureConfigFS() error {
	if _, err := os.Stat(gadgetPath); !os.IsNotExist(err) {
		return err
	}
	// libcomposite can load later than configfs. Don't stack mounts while
	// waiting for usb_gadget to appear.
	const configfsMagic = 0x62656570 // linux/magic.h
	var fs unix.Statfs_t
	if err := unix.Statfs(configFSPath, &fs); err != nil {
		return err
	}
	if fs.Type != configfsMagic {
		if err := unix.Mount("none", configFSPath, "configfs", 0, ""); err != nil {
			return err
		}
	}
	_, err := os.Stat(gadgetPath)
	return err
}

func (u *UsbGadget) rebuild(c Config, d Devices) error {
	u.quiesce()
	if err := ensureConfigFS(); err != nil {
		return u.fail(err)
	}
	if err := u.CheckUnmounted(); err != nil {
		return u.fail(err)
	}
	udc, err := findUDC()
	if err != nil {
		return u.fail(err)
	}
	u.udc = udc
	if err := u.cleanupStaleGadget(); err != nil {
		return u.fail(err)
	}
	err = u.build(c, d)
	if err == nil {
		err = u.waitReady(c, d)
	}
	if err != nil {
		// Never expose a partially verified layout while waiting for a retry.
		return u.fail(errors.Join(err, u.cleanupStaleGadget()))
	}
	u.identity = c
	u.enabledDevices.Store(&d)
	u.publish(Ready)
	u.log.Info().Str("udc", u.udc).Msg("USB gadget ready")
	return nil
}

func (u *UsbGadget) waitReady(c Config, d Devices) error {
	deadline := time.Now().Add(time.Second)
	for {
		err := u.verify(c, d)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Maintain checks topology, not host enumeration. A disconnected or sleeping
// PC is not a reason to interrupt the gadget.
func (u *UsbGadget) Maintain(c Config, d Devices) error {
	if u.closed || time.Now().Before(u.retryAt) {
		return nil
	}
	if !u.enabled {
		if bound, err := u.boundUDC(); err == nil && bound == "" {
			if u.phase.Load() != Disabled {
				u.publish(Disabled)
			}
			return nil
		}
		return u.SetEnabled(false, c, d)
	}
	if u.IsInitialized() {
		if err := u.verify(c, d); err != nil {
			u.quiesce()
			return u.fail(fmt.Errorf("USB verification failed: %w", err))
		}
		return nil
	}
	// A transient missing node can recover without a disconnect. Never
	// rebuild around a mounted disk, even on the automatic repair path.
	if u.phase.Load() == Faulted && u.identity == c && *u.enabledDevices.Load() == d && u.verify(c, d) == nil {
		u.publish(Ready)
		return nil
	}
	if err := c.Validate(d); err != nil {
		return u.fail(err)
	}
	if err := u.CheckUnmounted(); err != nil {
		return u.fail(err)
	}
	return u.rebuild(c, d)
}
