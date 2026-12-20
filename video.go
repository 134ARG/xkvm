package kvm

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/vencclock"
	"github.com/134ARG/xkvm/internal/videostream"
)

// Owned by the parent app so a native crash cannot overwrite the original floor.
var encoderClock = vencclock.New("/sys/class/devfreq/fdf40000.rkvenc", "/run/xkvm-venc-floor")

// Call with videoSessionMu held. Missing devfreq must not block video.
func syncEncoderClock() {
	enabled := getActiveSessions() > 0 && currentVideoState().Ready && configuredVideoTuning().PerformanceMode
	if err := encoderClock.Set(enabled); err != nil {
		nativeLogger.Warn().Err(err).Msg("could not update VENC frequency floor")
	}
}

var (
	lastVideoState       atomic.Pointer[native.VideoState]
	videoSleepModeCtx    context.Context
	videoSleepModeCancel context.CancelFunc
)

const (
	defaultVideoSleepModeDuration = 1 * time.Minute
)

func currentVideoState() native.VideoState {
	if state := lastVideoState.Load(); state != nil {
		return *state
	}
	return native.VideoState{}
}

func triggerVideoStateUpdate() {
	state := currentVideoState()
	go writeJSONRPCEvent("videoInputState", state, getCurrentSession())
	nativeLogger.Info().Interface("state", state).Msg("video state updated")
}

type videoStateResponse struct {
	Clock vencclock.Status `json:"clock"`
	native.VideoState
	Pipeline    *videostream.Snapshot `json:"pipeline,omitempty"`
	ActiveCodec *int32                `json:"activeCodec,omitempty"`
	Tuning      videostream.Tuning    `json:"tuning"`
	Playout     videostream.Playout   `json:"playout"`
}

func rpcGetVideoState() (videoStateResponse, error) {
	session := getCurrentSession()
	notifyFailsafeMode(session)
	state := videoStateResponse{Clock: encoderClock.Status(), VideoState: currentVideoState(), Tuning: configuredVideoTuning()}
	if session != nil {
		state.Pipeline = session.videoStats.Snapshot()
		state.ActiveCodec = &session.videoCodec
		state.Playout = session.playout
	}
	return state, nil
}

func applyRateControl(v videostream.Tuning) error {
	return nativeInstance.VideoSetRateControl(v.VideoQualityFactor, v.RateControl == "cbr", v.GOP, v.MaxReencode)
}

// Serialize updates with session replacement. Don't restart the encoder
// when only packet scheduling or the RTP header hint has changed.
func rpcSetVideoTuning(settings map[string]any) error {
	videoSessionMu.Lock()
	defer videoSessionMu.Unlock()
	previous := configuredVideoTuning()
	// Apply only the fields supplied. Don't let a client lacking a control
	// clear that setting when it edits a different part of the video form.
	v := previous
	if ms := previous.PlayoutMaxMS; ms != nil {
		delay := *ms
		v.PlayoutMaxMS = &delay
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &v); err != nil {
		return err
	}
	if err = v.Validate(); err != nil {
		return err
	}
	session := getCurrentSession()
	if v.PlayoutMaxMS != nil && (session == nil || session.playout.ID == 0) &&
		(previous.PlayoutMaxMS == nil || *v.PlayoutMaxMS != *previous.PlayoutMaxMS) {
		return fmt.Errorf("RTP playout-delay was not negotiated")
	}
	rateChanged := previous.VideoQualityFactor != v.VideoQualityFactor ||
		previous.RateControl != v.RateControl || previous.GOP != v.GOP || previous.MaxReencode != v.MaxReencode
	if rateChanged {
		if err := applyRateControl(v); err != nil {
			return err
		}
	}
	configLock.Lock()
	config.Tuning = v
	err = saveConfigLocked(configPath)
	if err != nil {
		config.Tuning = previous
	}
	configLock.Unlock()
	if err != nil {
		if rateChanged {
			if rollback := applyRateControl(previous); rollback != nil {
				return fmt.Errorf("save: %w; restore rate control: %v", err, rollback)
			}
		}
		return fmt.Errorf("save video settings: %w", err)
	}
	if previous.PerformanceMode != v.PerformanceMode {
		syncEncoderClock()
	}
	if session != nil {
		return session.videoSender.Configure(v, session.playout)
	}
	return nil
}

type rpcVideoSleepModeResponse struct {
	Supported bool `json:"supported"`
	Enabled   bool `json:"enabled"`
	Duration  int  `json:"duration"`
}

func rpcGetVideoSleepMode() rpcVideoSleepModeResponse {
	sleepMode, _ := nativeInstance.VideoGetSleepMode()
	return rpcVideoSleepModeResponse{
		Supported: nativeInstance.VideoSleepModeSupported(),
		Enabled:   sleepMode,
		Duration:  config.VideoSleepAfterSec,
	}
}

func rpcSetVideoSleepMode(duration int) error {
	if duration < 0 {
		duration = -1 // disable
	}

	config.VideoSleepAfterSec = duration
	if err := SaveConfig(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	// we won't restart the ticker here,
	// as the session can't be inactive when this function is called
	return nil
}

func stopVideoSleepModeTicker() {
	nativeLogger.Trace().Msg("stopping HDMI sleep mode ticker")

	if videoSleepModeCancel != nil {
		nativeLogger.Trace().Msg("canceling HDMI sleep mode ticker context")
		videoSleepModeCancel()
		videoSleepModeCancel = nil
		videoSleepModeCtx = nil
	}
}

func startVideoSleepModeTicker() {
	if !nativeInstance.VideoSleepModeSupported() {
		return
	}

	var duration time.Duration

	if config.VideoSleepAfterSec == 0 {
		duration = defaultVideoSleepModeDuration
	} else if config.VideoSleepAfterSec > 0 {
		duration = time.Duration(config.VideoSleepAfterSec) * time.Second
	} else {
		stopVideoSleepModeTicker()
		return
	}

	// Stop any existing timer and goroutine
	stopVideoSleepModeTicker()

	// Create new context for this ticker
	videoSleepModeCtx, videoSleepModeCancel = context.WithCancel(context.Background())

	go doVideoSleepModeTicker(videoSleepModeCtx, duration)
}

func doVideoSleepModeTicker(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()

	nativeLogger.Trace().Msg("HDMI sleep mode ticker started")

	for {
		select {
		case <-timer.C:
			if getActiveSessions() > 0 {
				nativeLogger.Warn().Msg("not going to enter HDMI sleep mode because there are active sessions")
				continue
			}

			nativeLogger.Trace().Msg("entering HDMI sleep mode")
			events.VideoSleep(true)
			if err := nativeInstance.VideoSetSleepMode(true); err != nil {
				events.VideoSleep(false)
			}
		case <-ctx.Done():
			nativeLogger.Trace().Msg("HDMI sleep mode ticker stopped")
			return
		}
	}
}
