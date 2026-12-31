package usbgadget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Never build on a partially removed tree. Retry only transient configfs
// busy responses, and only after verifying that the UDC is detached.
func (u *UsbGadget) cleanupStaleGadget() error {
	if err := u.unbind(); err != nil {
		return fmt.Errorf("unbind USB: %w", err)
	}
	if err := u.detachMetrics(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err := removeGadgetEntries(u.kvmGadgetPath)
		if err == nil {
			err = os.Remove(u.kvmGadgetPath)
			if err == nil || os.IsNotExist(err) {
				return nil
			}
		}
		if attempt >= 5 || (!errors.Is(err, syscall.EBUSY) && !errors.Is(err, syscall.ENOTEMPTY)) {
			return fmt.Errorf("remove gadget: %w", err)
		}
		time.Sleep(20 * time.Millisecond << attempt)
	}
}

// Only configuration directories contain function links and a strings
// group. The kernel removes the groups themselves with their parent.
func removeGadgetEntries(root string) error {
	var errs []error
	remove := func(path string) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	entries := func(path string) []os.DirEntry {
		list, err := os.ReadDir(path)
		if err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		return list
	}
	removeChildren := func(path string) {
		for _, entry := range entries(path) {
			if entry.IsDir() {
				remove(filepath.Join(path, entry.Name()))
			}
		}
	}

	configs := filepath.Join(root, "configs")
	for _, cfg := range entries(configs) {
		if !cfg.IsDir() {
			continue
		}
		dir := filepath.Join(configs, cfg.Name())
		for _, entry := range entries(dir) {
			if entry.Type()&os.ModeSymlink != 0 {
				remove(filepath.Join(dir, entry.Name()))
			}
		}
		removeChildren(filepath.Join(dir, "strings"))
		remove(dir)
	}
	removeChildren(filepath.Join(root, "functions"))
	removeChildren(filepath.Join(root, "strings"))
	return errors.Join(errs...)
}
