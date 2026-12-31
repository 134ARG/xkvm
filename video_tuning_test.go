package kvm

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/videostream"
)

type rateTestDevice struct {
	native.NativeInterface
	calls   int
	fail    bool
	lastGOP int32
	starts  int
	stops   int
	cbr     bool
}

func (d *rateTestDevice) VideoSetRateControl(v videostream.Tuning) error {
	d.calls++
	if d.fail {
		return errors.New("test device rejected update")
	}
	d.cbr, d.lastGOP = v.RateControl == "cbr", v.GOP
	return nil
}

func TestTuningRPC(t *testing.T) {
	oldDevice := nativeInstance
	oldSession := currentSessionPtr.Swap(nil)
	defer func() {
		nativeInstance = oldDevice
		currentSessionPtr.Store(oldSession)
	}()
	dev := &rateTestDevice{}
	nativeInstance = dev
	useTestConfig(t, t.TempDir())
	currentSessionPtr.Store(&Session{videoSender: videostream.NewSender(0, nil)})
	settings := map[string]any{"bitrate_kbps": float64(6000), "rate_control": "cbr", "gop": float64(120), "pacing_ms": float64(2), "playout_max_ms": nil}
	call := func() *rpcError {
		data, _ := json.Marshal(map[string]any{"settings": settings})
		_, err := rpcHandlers["setVideoTuning"].invoke(data)
		return err
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	if !currentConfig().Video.PerformanceMode || currentConfig().Video.Codec != videostream.Auto || dev.calls != 1 || !dev.cbr || dev.lastGOP != 120 {
		t.Fatalf("expected one rate update: %+v", dev)
	}
	settings["pacing_ms"] = float64(4)
	if err := call(); err != nil || dev.calls != 1 {
		t.Fatalf("transport change restarted VENC: %v", err)
	}
	b, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var restored Config
	if err = json.Unmarshal(b, &restored); err != nil || restored.Video.PacingMS != 4 || restored.Video.GOP != 120 || restored.Video.BitrateKbps != 6000 {
		t.Fatalf("bad persistence: %+v %v", restored.Video.Tuning, err)
	}
	settings["playout_max_ms"] = float64(0)
	if call() == nil || currentConfig().Video.PlayoutMaxMS != nil {
		t.Fatal("unnegotiated RTP extension was applied")
	}
	settings["playout_max_ms"] = nil
	settings["gop"] = float64(120.5)
	if call() == nil || dev.calls != 1 {
		t.Fatal("noninteger GOP accepted")
	}
	settings["gop"] = float64(60)
	dev.fail = true
	if call() == nil || currentConfig().Video.GOP != 120 {
		t.Fatal("failed encoder change persisted")
	}
	dev.fail = false
	configPath = t.TempDir()
	if call() == nil || currentConfig().Video.GOP != 120 || dev.lastGOP != 120 {
		t.Fatal("failed save did not roll back encoder")
	}
}

func (d *rateTestDevice) ConfigureStream(v videostream.Tuning, _ int32, start bool) error {
	if start {
		d.starts++
	}
	return d.VideoSetRateControl(v)
}

func (d *rateTestDevice) VideoStop() error       { d.stops++; return nil }
func (d *rateTestDevice) Available() bool        { return true }
func (d *rateTestDevice) VideoRequestIDR() error { return nil }
