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
	if err := n.VideoSetQualityFactor(5000); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("idle settings blocked for %v", elapsed)
	} else {
		t.Logf("four codec settings + bitrate: %v", elapsed)
	}
}
