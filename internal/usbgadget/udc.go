package usbgadget

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const udcClass = "/sys/class/udc"

// Only registered peripheral controllers are candidates, never the host DWC3.
func findUDC() (string, error) {
	entries, err := os.ReadDir(udcClass)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Name() == "fcc00000.usb" {
			return entry.Name(), nil
		}
	}
	if len(entries) != 1 {
		return "", fmt.Errorf("expected one USB device controller, found %d", len(entries))
	}
	return entries[0].Name(), nil
}

func readAttr(file string) (string, error) {
	b, err := os.ReadFile(file)
	return strings.TrimSuffix(string(b), "\n"), err
}

func (u *UsbGadget) boundUDC() (string, error) {
	name, err := readAttr(filepath.Join(u.kvmGadgetPath, "UDC"))
	if os.IsNotExist(err) {
		return "", nil
	}
	return name, err
}

func (u *UsbGadget) IsUDCBound() (bool, error) {
	if u == nil {
		return false, fmt.Errorf("USB gadget unavailable")
	}
	name, err := u.boundUDC()
	return name != "" && name == u.udc, err
}

func (u *UsbGadget) setUDC(name string) error {
	if err := writeAttr(filepath.Join(u.kvmGadgetPath, "UDC"), name); err != nil {
		return err
	}
	got, err := u.boundUDC()
	if err != nil {
		return err
	}
	if got != name {
		return fmt.Errorf("USB binding mismatch: expected %q, got %q", name, got)
	}
	return nil
}

func (u *UsbGadget) unbind() error {
	bound, err := u.boundUDC()
	if err != nil || bound == "" {
		return err
	}
	return u.setUDC("")
}

func (u *UsbGadget) bind() error {
	err := u.setUDC(u.udc)
	if err == nil || u.closeMetrics == nil {
		return err
	}
	u.log.Warn().Err(err).Msg("retrying USB bind without host metrics")
	if err := u.unbind(); err != nil {
		return err
	}
	if err := u.detachMetrics(); err != nil {
		return err
	}
	return u.setUDC(u.udc)
}
