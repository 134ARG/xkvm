package usbgadget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const storageFunction = "mass_storage.usb0"

func (u *UsbGadget) lun(attr string) string {
	return filepath.Join(u.kvmGadgetPath, "functions", storageFunction, "lun.0", attr)
}

func (u *UsbGadget) addStorage() error {
	dir := filepath.Join(u.kvmGadgetPath, "functions", storageFunction)
	if err := writeGroup(dir, gadgetAttributes{"stall": "0"}); err != nil {
		return err
	}
	// Fixed read-only, removable disk. lun.0 is created by the kernel.
	for name, value := range (gadgetAttributes{"cdrom": "0", "ro": "1", "removable": "1", "nofua": "1", "inquiry_string": "XKVM    Virtual Media"}) {
		if err := writeAttr(u.lun(name), value); err != nil {
			return err
		}
	}
	return os.Symlink(dir, filepath.Join(u.configC1Path, storageFunction))
}

// The kernel owns media state, including ejection initiated by the host.
func (u *UsbGadget) Image() (string, error) {
	if u == nil {
		return "", errors.New("USB gadget unavailable")
	}
	file, err := readAttr(u.lun("file"))
	if os.IsNotExist(err) {
		// An absent function is normal; a present but unreadable LUN is not.
		if _, statErr := os.Stat(u.lun("")); os.IsNotExist(statErr) {
			return "", nil
		}
	}
	return file, err
}

func (u *UsbGadget) CheckUnmounted() error {
	file, err := u.Image()
	if err != nil {
		return fmt.Errorf("cannot verify USB media: %w", err)
	}
	if file != "" {
		return errors.New("unmount virtual media before changing USB settings")
	}
	return nil
}

func (u *UsbGadget) SetImage(file string) error {
	if file != "" {
		if !u.IsInitialized() || !u.enabledDevices.Load().MassStorage {
			return errors.New("USB mass storage is not ready")
		}
		if err := u.verify(u.identity, *u.enabledDevices.Load()); err != nil {
			return err
		}
		if current, err := u.Image(); err != nil {
			return err
		} else if current != "" {
			return errors.New("another virtual medium is already mounted")
		}
	} else {
		current, err := u.Image()
		if err != nil || current == "" {
			return err
		}
		if err := writeAttr(u.lun("forced_eject"), "1"); err == nil {
			if err := u.CheckUnmounted(); err == nil {
				return nil
			}
		}
	}
	for attempt := 0; ; attempt++ {
		err := writeAttr(u.lun("file"), file)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EBUSY) || attempt >= 4 {
			return err
		}
		time.Sleep(50 * time.Millisecond << attempt)
	}
	actual, err := readAttr(u.lun("file"))
	if err != nil {
		return err
	}
	if actual != file {
		return errors.New("USB media readback mismatch")
	}
	return nil
}
