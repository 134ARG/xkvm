package hostevents

import (
	"fmt"
	"strconv"
	"sync"
	"time"
)

type Tracker struct {
	mu             sync.Mutex
	record         func(Event)
	state          Snapshot
	powerCandidate string
	powerSamples   int
	videoAsleep    bool
	lostSince      time.Time
	usbChanges     int
	usbSettle      time.Time
}

func NewTracker(record func(Event)) *Tracker { return &Tracker{record: record} }

func (t *Tracker) emit(e Event) {
	e.Snapshot = t.state
	t.record(e)
}

func (t *Tracker) Note(kind, value string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emit(Event{Kind: kind, Value: value})
}

// GPIO is polled every 100 ms. Require three identical samples, including
// for read errors, and never treat a missing signal as a power-off.
func (t *Tracker) Power(available, on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := "unavailable"
	if available {
		if on {
			state = "on"
		} else {
			state = "off"
		}
	}
	if t.powerCandidate != state {
		t.powerCandidate = state
		t.powerSamples = 0
	}
	if t.powerSamples < 3 {
		t.powerSamples++
	}
	if t.powerSamples < 3 || state == t.state.Power {
		return
	}
	before := t.state.Power
	t.state.Power = state
	if before == "" {
		return
	}
	if before == "unavailable" {
		t.emit(Event{Kind: "power.restored", Value: state})
	} else {
		t.emit(Event{Kind: "power." + state})
	}
}

// Configfs rebuilds can look just like unplugging a cable. Log the command
// separately and re-baseline once the host has enumerated the new interfaces.
func (t *Tracker) USBChange(kind string, change func() error) error {
	t.mu.Lock()
	t.usbChanges++
	t.mu.Unlock()
	err := change()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.usbChanges--
	t.usbSettle = time.Now().Add(2 * time.Second)
	t.state.USB = ""
	if err != nil {
		t.emit(Event{Kind: "usb.failed", Value: kind})
	} else {
		t.emit(Event{Kind: kind})
	}
	return err
}

func (t *Tracker) USB(state string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var next string
	switch state {
	case "configured":
		next = "connected"
	case "suspended":
		next = "suspended"
	case "not attached":
		next = "disconnected"
	default:
		return // transient enumeration or unreadable UDC
	}
	if t.usbChanges > 0 {
		return
	}
	if next == "connected" {
		t.usbSettle = time.Time{}
	}
	if time.Now().Before(t.usbSettle) {
		return
	}
	prev := t.state.USB
	t.state.USB = next
	if prev == "" || prev == next {
		return
	}
	if prev == "suspended" && next == "connected" {
		next = "resumed"
	}
	t.emit(Event{Kind: "usb." + next})
}

// Capture sleep is a blind interval, not a physical HDMI disconnection.
func (t *Tracker) VideoSleep(asleep bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.videoAsleep = asleep
	if asleep {
		t.state.HDMI = ""
		t.lostSince = time.Time{}
	}
}

func (t *Tracker) HDMI(ready bool, reason string, width, height int, fps float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.videoAsleep {
		return
	}
	previous := t.state.HDMI
	if !ready {
		switch reason {
		case "no_signal", "no_lock", "out_of_range":
		default:
			return
		}
		if previous == reason {
			return
		}
		t.state.HDMI = reason
		if t.lostSince.IsZero() {
			t.lostSince = time.Now()
		}
		if previous != "" {
			t.emit(Event{Kind: "hdmi." + reason, Previous: previous})
		}
		return
	}
	if width <= 0 || height <= 0 {
		return
	}
	mode := fmt.Sprintf("%d×%d", width, height)
	if fps > 0 {
		mode += " @ " + strconv.FormatFloat(fps, 'f', 2, 64) + " Hz"
	}
	if previous == mode {
		return
	}
	t.state.HDMI = mode
	if previous == "" {
		return
	}
	e := Event{Kind: "hdmi.mode", Value: mode, Previous: previous}
	if !t.lostSince.IsZero() {
		e.Kind = "hdmi.restored"
		e.DurationMS = time.Since(t.lostSince).Milliseconds()
		t.lostSince = time.Time{}
	}
	t.emit(e)
}
