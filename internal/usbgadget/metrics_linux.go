package usbgadget

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The host locates this vendor interface by signature and string, not by
// VID/PID or endpoint numbers (both depend on the user's gadget settings).
const metricsInterface = "XKVM Host Metrics"

func metricsDescriptors() ([]byte, []byte) {
	// USB FunctionFS v2 header; one interface, OUT and IN at each speed.
	d := make([]byte, 20)
	for _, packet := range []uint16{64, 512} {
		d = append(d, 9, 4, 0, 0, 2, 0xff, 0x58, 0x01, 1)
		for _, address := range []byte{0x01, 0x82} {
			d = append(d, 7, 5, address, 2, byte(packet), byte(packet>>8), 0)
		}
	}
	for i, value := range []uint32{3, uint32(len(d)), 3, 3, 3} {
		binary.LittleEndian.PutUint32(d[i*4:], value)
	}
	strings := append(make([]byte, 18), metricsInterface+"\x00"...)
	for i, value := range []uint32{2, uint32(len(strings)), 1, 1} {
		binary.LittleEndian.PutUint32(strings[i*4:], value)
	}
	binary.LittleEndian.PutUint16(strings[16:], 0x409)
	return d, strings
}

func (u *UsbGadget) metricsPaths() (string, string, string, string) {
	instance := u.name + "-metrics"
	function := "ffs." + instance
	return instance, filepath.Join(u.kvmGadgetPath, "functions", function),
		filepath.Join(u.configC1Path, function), filepath.Join("/run", function)
}

// Prepare the descriptors before linking. Keep ep0 open for the lifetime
// of the gadget: closing it while still bound can disconnect all functions.
func (u *UsbGadget) attachMetrics() (err error) {
	instance, dir, link, mount := u.metricsPaths()
	if err = os.Mkdir(dir, 0755); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			u.detachMetrics()
		}
	}()
	if err = os.MkdirAll(mount, 0700); err != nil {
		return err
	}
	if err = unix.Mount(instance, mount, "functionfs", 0, ""); err != nil {
		return err
	}
	var fds []int
	stop, done := make(chan struct{}), make(chan struct{})
	started := false
	u.closeMetrics = func() {
		if started {
			close(stop)
			<-done
		}
		for i := len(fds) - 1; i >= 0; i-- {
			_ = unix.Close(fds[i])
		}
	}
	desc, str := metricsDescriptors()
	for i := 0; i < 3; i++ {
		fd, e := unix.Open(filepath.Join(mount, fmt.Sprintf("ep%d", i)), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
		if e != nil {
			return e
		}
		fds = append(fds, fd)
		if i == 0 {
			if err = writeEndpoint(fd, desc); err != nil {
				return err
			}
			if err = writeEndpoint(fd, str); err != nil {
				return err
			}
		}
	}
	if err = os.Symlink(dir, link); err != nil {
		return err
	}
	u.log.Info().Str("function", instance).Msg("USB host metrics interface prepared")
	started = true
	go func() {
		defer close(done)
		readMetrics(fds[0], fds[1], fds[2], stop, u.metrics)
	}()
	return nil
}

// The caller first unbinds the UDC, which wakes blocked bulk IO. A previous
// process may also have exited without unmounting its FunctionFS instance.
func (u *UsbGadget) detachMetrics() {
	_, dir, link, mount := u.metricsPaths()
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		u.log.Warn().Err(err).Msg("unlink USB metrics")
	}
	if u.closeMetrics != nil {
		u.closeMetrics()
		u.closeMetrics = nil
	}
	if _, err := os.Stat(filepath.Join(mount, "ep0")); err == nil {
		if err = unix.Unmount(mount, 0); err != nil {
			u.log.Warn().Err(err).Msg("unmount USB metrics")
		}
	}
	for _, path := range []string{mount, dir} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			u.log.Warn().Err(err).Str("path", path).Msg("remove USB metrics directory")
		}
	}
}

func writeEndpoint(fd int, data []byte) error {
	for {
		n, err := unix.Write(fd, data)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n != len(data) {
			return errors.New("short FunctionFS write")
		}
		return nil
	}
}

// Bulk packets are not line boundaries. Discard one oversized line without
// treating a suffix as a new report, and never splice across enumeration.
type metricsLines struct {
	pending  []byte
	dropping bool
}

func (l *metricsLines) push(data []byte, line func([]byte)) {
	for len(data) > 0 {
		part, rest, end := bytes.Cut(data, []byte{'\n'})
		if len(l.pending)+len(part) > 4096 {
			l.dropping = true
		}
		if !l.dropping {
			l.pending = append(l.pending, part...)
		}
		if !end {
			return
		}
		if !l.dropping && len(l.pending) > 0 {
			line(l.pending)
		}
		l.pending = l.pending[:0]
		l.dropping = false
		data = rest
	}
}

func readMetrics(control, out, in int, stop <-chan struct{}, receive HostMetricsHandler) {
	var lines metricsLines
	var packet [512]byte
	var events [12 * 4]byte
	enabled := false
	defer receive(nil)
	for {
		select {
		case <-stop:
			return
		default:
		}
		// Drain ep0 before reading the next packet. A disable or unbind wakes
		// a pending OUT read or IN write with ESHUTDOWN.
		n, err := unix.Read(control, events[:])
		if err == unix.EINTR {
			continue
		}
		for off := 8; off < n; off += 12 {
			switch events[off] {
			case 1, 3: // UNBIND, DISABLE
				enabled = false
				lines = metricsLines{}
				receive(nil)
			case 2: // ENABLE
				enabled = true
				lines = metricsLines{}
			}
		}
		if !enabled {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		n, err = unix.Read(out, packet[:])
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			lines = metricsLines{}
			receive(nil)
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		// A USB zero-length packet can terminate an exact-size transfer.
		// It is not an NDJSON delimiter or a disconnection.
		if n == 0 {
			continue
		}
		lines.push(packet[:n], func(line []byte) {
			// Plain NDJSON also works without acknowledgements. An agent that asks
			// for a receipt uses it to test the complete path before leaving TCP.
			if seq := receive(line); seq != 0 {
				if err := writeEndpoint(in, []byte(fmt.Sprintf("{\"ack\":%d}\n", seq))); err != nil {
					receive(nil)
				}
			}
		})
	}
}
