package kvm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/vencclock"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/rs/zerolog"
)

type rateTestDevice struct {
	native.EmptyNativeInterface
	calls       int
	fail        bool
	lastGOP     int32
	lastRetries int32
	starts      int
	stops       int
	cbr         bool
}

func (d *rateTestDevice) VideoSetRateControl(_ float64, cbr bool, gop, maxReencode int32) error {
	d.calls++
	if d.fail {
		return errors.New("test device rejected update")
	}
	d.cbr, d.lastGOP, d.lastRetries = cbr, gop, maxReencode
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
	if !config.PerformanceMode || config.VideoCodec != videostream.Auto || dev.calls != 1 || !dev.cbr || dev.lastGOP != 120 {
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

func (d *rateTestDevice) VideoStart() error { d.starts++; return nil }
func (d *rateTestDevice) VideoStop() error  { d.stops++; return nil }

func TestSessionVideoHardware(t *testing.T) {
	oldDevice, oldConfig, oldPath, oldController := nativeInstance, config, configPath, encoderClock
	oldSession := currentSessionPtr.Swap(&Session{videoSender: videostream.NewSender(1, nil), videoCodec: 1, playout: videostream.Playout{ID: 5}})
	oldState := lastVideoState.Swap(&native.VideoState{Ready: true})
	oldCount := getActiveSessions()
	defer func() {
		nativeInstance, config, configPath, encoderClock = oldDevice, oldConfig, oldPath, oldController
		currentSessionPtr.Store(oldSession)
		lastVideoState.Store(oldState)
		actionSessions = oldCount
	}()
	dev := &rateTestDevice{}
	nativeInstance = dev
	dir := t.TempDir()
	configPath = filepath.Join(dir, "video.json")
	config = &Config{Tuning: videostream.DefaultTuning()}
	for name, value := range map[string]string{"min_freq": "297000000", "max_freq": "400000000", "available_frequencies": "297000000 400000000", "cur_freq": "297000000"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	encoderClock = vencclock.New(dir, filepath.Join(dir, "lease"))
	check := func(hz int64) {
		t.Helper()
		if got := encoderClock.Status(); got.MinimumHz != hz || got.Failed {
			t.Fatal(got)
		}
	}
	actionSessions = 1
	onFirstSessionConnected()
	check(400000000)
	if err := rpcSetVideoTuning(map[string]any{"video_performance_mode": false}); err != nil {
		t.Fatal(err)
	}
	check(297000000)
	if dev.calls != 0 {
		t.Fatal("clock toggling restarted VENC")
	}
	if err := rpcSetVideoTuning(map[string]any{"video_performance_mode": true, "video_max_reencode": 1, "video_gop": 60}); err != nil {
		t.Fatal(err)
	}
	check(400000000)
	if dev.calls != 1 || dev.lastRetries != 1 || dev.lastGOP != 60 {
		t.Fatal("rate changes not grouped")
	}
	if err := rpcSetVideoTuning(map[string]any{"video_max_reencode": 4, "video_playout_max_ms": 20}); err == nil || *config.PlayoutMaxMS != 0 {
		t.Fatal("invalid patch leaked")
	}
	restoreNativeVideo()
	check(400000000)
	if dev.starts != 2 || dev.lastRetries != 1 {
		t.Fatal("native restart did not restore settings")
	}
	lastVideoState.Store(&native.VideoState{})
	syncEncoderClock()
	check(297000000)
	lastVideoState.Store(&native.VideoState{Ready: true})
	syncEncoderClock()
	check(400000000)
	onLastSessionDisconnected() // delayed callback, another viewer still connected
	check(400000000)
	decrActiveSessions()
	onLastSessionDisconnected()
	check(297000000)
	if dev.stops != 1 {
		t.Fatal("unexpected stop count")
	}
}
