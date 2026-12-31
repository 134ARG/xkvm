package usbgadget

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type gadgetAttributes map[string]string
type hidFunction struct {
	device     string
	attrs      gadgetAttributes
	reportDesc []byte
}

func (d Devices) hids() []hidFunction {
	var list []hidFunction
	if d.Keyboard {
		list = append(list, keyboardConfig)
	}
	if d.AbsoluteMouse {
		list = append(list, absoluteMouseConfig)
	}
	if d.RelativeMouse {
		list = append(list, relativeMouseConfig)
	}
	return list
}

// configfs consumes a write, not a truncate. In particular a zero-length
// write would not detach the controller or eject the backing file.
func writeAttr(file, value string) error {
	if value == "" {
		value = "\n"
	}
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	n, err := f.WriteString(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if n != len(value) {
		return io.ErrShortWrite
	}
	return closeErr
}

func writeGroup(dir string, attrs gadgetAttributes) error {
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	for name, value := range attrs {
		if err := writeAttr(filepath.Join(dir, name), value); err != nil {
			return err
		}
	}
	return nil
}

// Link functions in fixed interface order. All attributes, including lun.0,
// must be written before linking; the final UDC write enables the layout.
func (u *UsbGadget) build(c Config, d Devices) error {
	root := u.kvmGadgetPath
	if err := writeGroup(root, gadgetAttributes{"idVendor": c.VendorId, "idProduct": c.ProductId, "bcdUSB": "0x0200", "bcdDevice": "0x0100"}); err != nil {
		return err
	}
	if err := writeGroup(filepath.Join(root, "strings/0x409"), c.strings()); err != nil {
		return err
	}
	if err := writeGroup(u.configC1Path, gadgetAttributes{"MaxPower": "250"}); err != nil {
		return err
	}
	if err := writeGroup(filepath.Join(u.configC1Path, "strings/0x409"), gadgetAttributes{"configuration": "Config 1: HID"}); err != nil {
		return err
	}
	for _, hid := range d.hids() {
		dir := filepath.Join(root, "functions", hid.device)
		if err := writeGroup(dir, hid.attrs); err != nil {
			return err
		}
		if err := writeAttr(filepath.Join(dir, "report_desc"), string(hid.reportDesc)); err != nil {
			return err
		}
		if err := os.Symlink(dir, filepath.Join(u.configC1Path, hid.device)); err != nil {
			return err
		}
	}
	if d.MassStorage {
		if err := u.addStorage(); err != nil {
			return err
		}
	}
	if u.metrics != nil {
		if err := u.attachMetrics(); err != nil {
			u.log.Warn().Err(err).Msg("USB metrics unavailable; keeping standard gadget")
			if cleanup := u.detachMetrics(); cleanup != nil {
				return cleanup
			}
		}
	}
	return u.bind()
}

func (c Config) strings() gadgetAttributes {
	return gadgetAttributes{"serialnumber": c.SerialNumber, "manufacturer": c.Manufacturer, "product": c.Product}
}

func (c Config) Validate(d Devices) error {
	if d == (Devices{}) {
		return fmt.Errorf("select at least one USB function")
	}
	for _, id := range []string{c.VendorId, c.ProductId} {
		if _, err := strconv.ParseUint(id, 0, 16); err != nil {
			return fmt.Errorf("invalid USB ID %q", id)
		}
	}
	for name, s := range c.strings() {
		if len(s) > 126 || strings.ContainsAny(s, "\x00\r\n") {
			return fmt.Errorf("invalid USB %s", name)
		}
	}
	return nil
}

func (u *UsbGadget) verify(c Config, d Devices) error {
	bound, err := u.IsUDCBound()
	if err != nil {
		return err
	}
	if !bound {
		return fmt.Errorf("gadget is not bound to %s", u.udc)
	}
	if _, err := os.Stat(filepath.Join(udcClass, u.udc)); err != nil {
		return err
	}
	for key, want := range map[string]string{"idVendor": c.VendorId, "idProduct": c.ProductId} {
		got, err := readAttr(filepath.Join(u.kvmGadgetPath, key))
		if err != nil {
			return err
		}
		id, _ := strconv.ParseUint(want, 0, 16)
		actual, err := strconv.ParseUint(got, 0, 16)
		if err != nil || id != actual {
			return fmt.Errorf("USB %s mismatch", key)
		}
	}
	for key, want := range c.strings() {
		got, err := readAttr(filepath.Join(u.kvmGadgetPath, "strings/0x409", key))
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("USB %s mismatch", key)
		}
	}
	expected := make(map[string]bool)
	for _, h := range d.hids() {
		expected[h.device] = true
		path, err := u.hidDevicePath(h.device)
		if err != nil {
			return err
		}
		var stat unix.Stat_t
		if err := unix.Stat(path, &stat); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		dev, err := readAttr(filepath.Join(u.kvmGadgetPath, "functions", h.device, "dev"))
		if err != nil {
			return err
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFCHR || dev != fmt.Sprintf("%d:%d", unix.Major(uint64(stat.Rdev)), unix.Minor(uint64(stat.Rdev))) {
			return fmt.Errorf("incorrect HID node %s", path)
		}
	}
	if d.MassStorage {
		expected[storageFunction] = true
		if ro, err := readAttr(u.lun("ro")); err != nil || ro != "1" {
			return fmt.Errorf("missing or writable USB backing device")
		}
		if _, err := os.Stat(u.lun("file")); err != nil {
			return err
		}
	}
	if u.closeMetrics != nil {
		_, _, _, mount := u.metricsPaths()
		for _, ep := range []string{"ep0", "ep1", "ep2"} {
			if _, err := os.Stat(filepath.Join(mount, ep)); err != nil {
				return err
			}
		}
		expected["ffs."+u.name+"-metrics"] = true
	}
	entries, err := os.ReadDir(u.configC1Path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		name := entry.Name()
		if !expected[name] {
			return fmt.Errorf("unexpected USB function %s", name)
		}
		link, err := os.Stat(filepath.Join(u.configC1Path, name))
		if err != nil {
			return err
		}
		fn, err := os.Stat(filepath.Join(u.kvmGadgetPath, "functions", name))
		if err != nil {
			return err
		}
		if !os.SameFile(fn, link) {
			return fmt.Errorf("incorrect USB link %s", name)
		}
		delete(expected, name)
	}
	for name := range expected {
		return fmt.Errorf("missing USB link %s", name)
	}
	return nil
}

func (u *UsbGadget) metricsPaths() (string, string, string, string) {
	instance := u.name + "-metrics"
	function := "ffs." + instance
	return instance, filepath.Join(u.kvmGadgetPath, "functions", function),
		filepath.Join(u.configC1Path, function), filepath.Join("/run", function)
}
