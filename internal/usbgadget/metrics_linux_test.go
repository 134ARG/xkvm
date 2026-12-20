package usbgadget

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMetricsDescriptors(t *testing.T) {
	d, s := metricsDescriptors()
	for _, tc := range []struct {
		blob  []byte
		magic uint32
	}{{d, 3}, {s, 2}} {
		if binary.LittleEndian.Uint32(tc.blob) != tc.magic || int(binary.LittleEndian.Uint32(tc.blob[4:])) != len(tc.blob) {
			t.Fatalf("bad FunctionFS header: %x", tc.blob)
		}
	}
	if !bytes.Equal(s[18:], []byte("XKVM Host Metrics\x00")) {
		t.Fatal("USB interface string must match the Linux host agent")
	}
	for i, size := range []uint16{64, 512} {
		block := d[20+i*23:]
		if !bytes.Equal(block[:9], []byte{9, 4, 0, 0, 2, 0xff, 0x58, 1, 1}) {
			t.Fatal("wrong vendor interface")
		}
		for j, addr := range []byte{1, 0x82} {
			ep := block[9+j*7:]
			if ep[2] != addr || ep[3] != 2 || binary.LittleEndian.Uint16(ep[4:]) != size {
				t.Fatalf("bad endpoint: %x", ep)
			}
		}
	}
}

func TestMetricsFraming(t *testing.T) {
	var lines metricsLines
	var reports []string
	emit := func(line []byte) { reports = append(reports, string(line)) }
	lines.push([]byte("a\nb"), emit)
	lines.push([]byte("c\n\n"), emit)
	lines.push(bytes.Repeat([]byte("x"), 4097), emit)
	lines.push([]byte("ignore\nnext\n"), emit)
	if strings.Join(reports, ",") != "a,bc,next" {
		t.Fatal(reports)
	}
}

func TestMetricsEndpointExchange(t *testing.T) {
	pipe := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}
	control, event := pipe()
	out, hostWrite := pipe()
	hostRead, in := pipe()
	ctrlFD := int(control.Fd())
	if err := unix.SetNonblock(ctrlFD, true); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	line := strings.Repeat("x", 1300)
	go func() {
		defer close(done)
		readMetrics(ctrlFD, int(out.Fd()), int(in.Fd()), stop, func(data []byte) uint64 {
			if string(data) == line {
				return 42
			}
			return 0
		})
	}()
	var enable [12]byte
	enable[8] = 2
	if _, err := event.Write(enable[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := hostWrite.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := hostRead.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	want := "{\"ack\":42}\n"
	buf := make([]byte, len(want))
	_, err := io.ReadFull(hostRead, buf)
	close(stop)
	hostWrite.Close() // UDC unbind wakes the outstanding read.
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked endpoint shutdown")
	}
	if err != nil || string(buf) != want {
		t.Fatalf("invalid receipt %q (%v)", buf, err)
	}
}
