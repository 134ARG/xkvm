package usbgadget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// gadgetUnbindSettleDelay gives the kernel a moment to finish tearing down a
// just-unbound gadget before its function directories and symlinks are removed.
// Without it, configfs rmdir can fail with EBUSY and leave stale symlinks
// behind, which would keep a now-disabled function enabled after a rebuild.
const gadgetUnbindSettleDelay = 100 * time.Millisecond

// cleanupStaleGadget removes any leftover USB gadget configuration from previous runs
func (u *UsbGadget) cleanupStaleGadget() error {
	// Check if the gadget directory exists
	if _, err := os.Stat(u.kvmGadgetPath); os.IsNotExist(err) {
		u.log.Debug().Msg("no stale gadget found, proceeding with fresh init")
		return nil
	}

	u.log.Info().Str("path", u.kvmGadgetPath).Msg("found stale USB gadget, cleaning up")

	// Try to unbind UDC if it's bound. Read the gadget's own UDC file so
	// stale cleanup also works after a service restart, before u.udc is set.
	if err := u.unbindStaleGadgetUDC(); err != nil {
		u.log.Warn().Err(err).Msg("failed to unbind UDC during cleanup")
	}

	u.detachMetrics()

	// configfs owns the groups and their attribute files. Remove only
	// user-created links and directories, in the reverse order of creation.
	if err := removeGadgetEntries(u.kvmGadgetPath); err != nil {
		u.log.Warn().Err(err).Msg("failed to remove USB gadget entries")
	}

	// Finally, remove the gadget directory itself
	if err := os.Remove(u.kvmGadgetPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove gadget directory: %w", err)
	}

	u.log.Info().Msg("stale USB gadget cleaned up successfully")
	return nil
}

func (u *UsbGadget) unbindStaleGadgetUDC() error {
	udcPath := filepath.Join(u.kvmGadgetPath, "UDC")
	content, err := os.ReadFile(udcPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read UDC file: %w", err)
	}

	if strings.TrimSpace(string(content)) == "" {
		return nil
	}
	if err := os.WriteFile(udcPath, []byte("\n"), 0644); err != nil {
		return err
	}
	// Let the kernel settle before the caller removes function dirs/symlinks.
	time.Sleep(gadgetUnbindSettleDelay)
	return nil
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

// IsInitialized reports whether Init() has successfully built and bound the
// gadget. It is called on every HID report, so it must stay allocation- and
// syscall-free.
func (u *UsbGadget) IsInitialized() bool {
	if u == nil {
		return false
	}
	return u.initialized.Load()
}
