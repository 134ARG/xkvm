package usbgadget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Function names (hid.usbN) are stable; Linux allocates hidg minors when
// functions are created. Resolve again on each open, never guess on error.
func (u *UsbGadget) hidDevicePath(key string) (string, error) {
	dir, err := u.GetPath(key)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "dev")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	major, minor, ok := strings.Cut(strings.TrimSpace(string(data)), ":")
	_, majorErr := strconv.ParseUint(major, 10, 32)
	n, minorErr := strconv.ParseUint(minor, 10, 32)
	if !ok || majorErr != nil || minorErr != nil {
		return "", fmt.Errorf("invalid HID device number in %s: %q", path, data)
	}
	return fmt.Sprintf("/dev/hidg%d", n), nil
}

// hidWriteLocked is the shared low-level HID report write path used by the mouse
// devices. The caller must hold the relevant device lock.
//
// It lazily opens the device by function name (O_RDWR) into *file, writes data with
// the given timeout, and manages the handle on failure. A deadline timeout leaves
// the handle open for the next report (the host endpoint is full); on
// any other error the handle is closed so the next call reopens it.
//
// HID operations suspended during USB reconfiguration are skipped here, under the
// device lock, so a late report cannot reopen a HID file that the reconfigure
// path just closed.
func (u *UsbGadget) hidWriteLocked(file **os.File, key string, data []byte, timeout time.Duration, counterName string) error {
	if u.IsHidSuspended() {
		return nil
	}

	if *file == nil {
		devicePath, err := u.hidDevicePath(key)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(devicePath, os.O_RDWR, 0666)
		if err != nil {
			return fmt.Errorf("failed to open %s: %w", devicePath, err)
		}
		*file = f
	}

	if _, err := u.writeWithTimeoutDuration(*file, data, timeout); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		devicePath := (*file).Name()
		(*file).Close()
		*file = nil
		u.logWithSuppression(counterName, 100, u.log, err, "failed to write to %s", devicePath)
		return err
	}
	u.resetLogSuppressionCounter(counterName)
	return nil
}
