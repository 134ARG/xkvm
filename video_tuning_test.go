package kvm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/rs/zerolog"
)

type rateTestDevice struct {
	native.EmptyNativeInterface
	calls   int
	fail    bool
	lastGOP int32
	cbr     bool
}

func (d *rateTestDevice) VideoSetRateControl(_ float64, cbr bool, gop int32) error {
	d.calls++
	if d.fail {
		return errors.New("test device rejected update")
	}
	d.cbr, d.lastGOP = cbr, gop
	return nil
}

func TestTuningRPC(t *testing.T) {
	oldDevice, oldConfig, oldPath := nativeInstance, config, configPath
	oldSession := currentSessionPtr.Swap(nil)
	defer func() {
		nativeInstance, config, configPath = oldDevice, oldConfig, oldPath
		currentSessionPtr.Store(oldSession)
	}()
	dev := &rateTestDevice{}
	nativeInstance = dev
	configPath = filepath.Join(t.TempDir(), "video.json")
	config = &Config{Tuning: videostream.DefaultTuning()}
	currentSessionPtr.Store(&Session{videoSender: videostream.NewSender(0, nil)})
	settings := map[string]any{"video_quality_factor": float64(6000), "video_rate_control": "cbr", "video_gop": float64(120), "video_pacing_ms": float64(2), "video_playout_max_ms": nil}
	call := func() error {
		_, err := callRPCHandler(zerolog.Nop(), rpcHandlers["setVideoTuning"], map[string]any{"settings": settings})
		return err
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	if dev.calls != 1 || !dev.cbr || dev.lastGOP != 120 {
		t.Fatalf("expected one rate update: %+v", dev)
	}
	settings["video_pacing_ms"] = float64(4)
	if err := call(); err != nil || dev.calls != 1 {
		t.Fatalf("transport change restarted VENC: %v", err)
	}
	b, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var restored Config
	if err = json.Unmarshal(b, &restored); err != nil || restored.PacingMS != 4 || restored.GOP != 120 || restored.VideoQualityFactor != 6000 {
		t.Fatalf("bad persistence: %+v %v", restored.Tuning, err)
	}
	settings["video_playout_max_ms"] = float64(0)
	if call() == nil || config.PlayoutMaxMS != nil {
		t.Fatal("unnegotiated RTP extension was applied")
	}
	settings["video_playout_max_ms"] = nil
	settings["video_gop"] = float64(120.5)
	if call() == nil || dev.calls != 1 {
		t.Fatal("noninteger GOP accepted")
	}
	settings["video_gop"] = float64(60)
	dev.fail = true
	if call() == nil || config.GOP != 120 {
		t.Fatal("failed encoder change persisted")
	}
	dev.fail = false
	configPath = t.TempDir()
	if call() == nil || config.GOP != 120 || dev.lastGOP != 120 {
		t.Fatal("failed save did not roll back encoder")
	}
}
