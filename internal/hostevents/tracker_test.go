package hostevents

import (
	"slices"
	"testing"
	"time"
)

func TestHardwareObservations(t *testing.T) {
	var events []Event
	tr := NewTracker(func(e Event) { events = append(events, e) })
	power := func(available, on bool) {
		for range 3 {
			tr.Power(available, on)
		}
	}
	power(true, true)
	tr.USB("configured")
	tr.HDMI(true, "", 1920, 1080, 60)
	tr.Power(true, false)
	power(true, true)
	tr.USB("configured")
	tr.HDMI(true, "", 1920, 1080, 60)
	if len(events) > 0 {
		t.Fatal("startup, unchanged state or bounce logged")
	}
	power(false, false)
	power(true, true)
	power(true, false)
	tr.USB("suspended")
	tr.USB("configured")
	tr.USB("not attached")
	tr.USB("addressed")
	tr.USB("configured")
	tr.HDMI(true, "", 1280, 720, 59.94)
	tr.HDMI(false, "no_signal", 0, 0, 0)
	tr.HDMI(false, "no_signal", 0, 0, 0)
	tr.lostSince = time.Now().Add(-time.Second)
	tr.HDMI(true, "", 1280, 720, 59.94)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []string{"power.unavailable", "power.restored", "power.off", "usb.suspended", "usb.resumed", "usb.disconnected", "usb.connected", "hdmi.mode", "hdmi.no_signal", "hdmi.restored"}) {
		t.Fatal(kinds)
	}
	if events[7].Previous != "1920×1080 @ 60.00 Hz" || events[9].DurationMS < 1000 || events[9].Snapshot.Power != "off" {
		t.Fatalf("missing context: %+v", events)
	}
}

func TestMaintenanceNotAnOutage(t *testing.T) {
	var events []Event
	tr := NewTracker(func(e Event) { events = append(events, e) })
	tr.HDMI(true, "", 1920, 1080, 60)
	tr.VideoSleep(true)
	tr.HDMI(false, "no_signal", 0, 0, 0)
	tr.VideoSleep(false)
	tr.HDMI(true, "", 1920, 1080, 60)
	tr.USB("configured")
	err := tr.USBChange("usb.reconfigured", func() error { tr.USB("not attached"); return nil })
	tr.USB("not attached")
	tr.USB("configured")
	if err != nil || len(events) != 1 || events[0].Kind != "usb.reconfigured" {
		t.Fatalf("maintenance noise: %+v", events)
	}
	tr.USB("not attached")
	if len(events) != 2 || events[1].Kind != "usb.disconnected" {
		t.Fatal("missed real disconnect")
	}
}
