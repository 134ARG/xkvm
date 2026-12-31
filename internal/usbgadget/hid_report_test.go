package usbgadget

import (
	"bytes"
	"io"
	"os"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func reportPipe(t *testing.T, dest **os.File) func(...byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	*dest = w
	t.Cleanup(func() { r.Close(); w.Close() })
	return func(want ...byte) {
		t.Helper()
		got := make([]byte, len(want))
		if err := r.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("got %v, %v; want %v", got, err, want)
		}
	}
}

func TestMouseReleaseAndWheel(t *testing.T) {
	l := zerolog.Nop()
	u := New("test", &l, nil, nil)
	u.phase.Store(Ready)
	u.enabledDevices.Store(&Devices{AbsoluteMouse: true, RelativeMouse: true, Keyboard: true})
	abs := reportPipe(t, &u.absMouseHidFile)
	rel := reportPipe(t, &u.relMouseHidFile)
	kbd := reportPipe(t, &u.keyboardWriteHidFile)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Modifiers live outside the ordinary key array but must time out too.
	check(u.KeypressReport(LeftShift, true))
	kbd(2, 0, 0, 0, 0, 0, 0, 0)
	kbd(0, 0, 0, 0, 0, 0, 0, 0)
	check(u.KeyboardReport(2, []byte{4}))
	kbd(2, 0, 4, 0, 0, 0, 0, 0)
	check(u.AbsMouseReport(0x1234, 0x5678, 0xf8))
	abs(1, 24, 0x34, 0x12, 0x78, 0x56)
	check(u.RelMouseReport(-2, 5, 17))
	rel(17, 254, 5, 0, 0)
	check(u.WheelReport(-1, 2))
	abs(2, 255, 2)
	check(u.ReleaseHeldInput())
	kbd(0, 0, 0, 0, 0, 0, 0, 0)
	abs(1, 0, 0x34, 0x12, 0x78, 0x56)
	rel(0, 0, 0, 0, 0)
	check(u.ReleaseHeldInput())
	// No extra release is queued, including on the unused wheel interface.
	check(u.AbsMouseReport(42, 5, 1))
	abs(1, 1, 42, 0, 5, 0)
	u.enabledDevices.Store(&Devices{RelativeMouse: true, Keyboard: true})
	check(u.RelMouseReport(0, 0, 4))
	check(u.WheelReport(1, -1))
	rel(4, 0, 0, 0, 0, 4, 0, 0, 1, 255)
}
