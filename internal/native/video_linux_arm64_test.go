//go:build !hosttest

package native

import (
	"testing"
	"time"
)

// Exercise the real CGO control path without opening V4L2 or starting VENC.
// This runs alongside the service on the board, using process-local state.
func TestIdleEncoderChanges(t *testing.T) {
	n := &Native{}
	start := time.Now()
	for _, codec := range []int32{0, 1, 1, 0} {
		if err := n.VideoSetEncoder(codec); err != nil {
			t.Fatal(err)
		}
		if got, err := n.VideoGetEncoder(); err != nil || got != codec {
			t.Fatalf("codec %d: got %d (%v)", codec, got, err)
		}
	}
	for _, gop := range []int32{30, 60, 120, 300} {
		for _, cbr := range []bool{true, false} {
			if err := n.VideoSetRateControl(5000, cbr, gop, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n.VideoSetRateControl(7000, true, 30, 4) == nil || n.VideoSetRateControl(7000, false, 30, -1) == nil {
		t.Fatal("accepted invalid re-encode limit")
	}
	if n.VideoSetRateControl(7000, true, 0, 1) == nil {
		t.Fatal("accepted invalid GOP")
	}
	if got, err := n.VideoGetBitrateKbps(); err != nil || got != 5000 {
		t.Fatalf("invalid change modified bitrate: %v (%v)", got, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("idle settings blocked for %v", elapsed)
	} else {
		t.Logf("idle codec, mode, GOP and bitrate settings: %v", elapsed)
	}
}
