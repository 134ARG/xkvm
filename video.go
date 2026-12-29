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
	enabled := getActiveSessions() > 0 && currentVideoState().Ready && currentConfig().Video.PerformanceMode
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
	state := videoStateResponse{Clock: encoderClock.Status(), VideoState: currentVideoState(), Tuning: currentConfig().Video.Tuning}
	if session != nil {
		state.Pipeline = session.videoStats.Snapshot()
		state.ActiveCodec = &session.videoCodec
		state.Playout = session.playout
	}
	return state, nil
}

func applyRateControl(v videostream.Tuning) error {
	return nativeInstance.VideoSetRateControl(v.BitrateKbps, v.RateControl == "cbr", v.GOP, v.MaxReencode)
}

// Serialize updates with session replacement. Don't restart the encoder
// when only packet scheduling or the RTP header hint has changed.
func rpcSetVideoTuning(settings map[string]any) error {
	videoSessionMu.Lock()
	defer videoSessionMu.Unlock()
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	session := getCurrentSession()
	var rateChanged, performanceChanged bool
	var tuning videostream.Tuning
	err = updateDeviceConfig(func(c *Config) error {
		// Merge the patch into a private copy, including the nullable playout hint.
		previous := currentConfig().Video.Tuning
		if err := decodeRPCFields(data, &c.Video.Tuning); err != nil {
			return err
		}
		tuning = c.Video.Tuning
		if err := tuning.Validate(); err != nil {
			return err
		}
		if tuning.PlayoutMaxMS != nil && (session == nil || session.playout.ID == 0) &&
			(previous.PlayoutMaxMS == nil || *tuning.PlayoutMaxMS != *previous.PlayoutMaxMS) {
			return fmt.Errorf("RTP playout-delay was not negotiated")
		}
		rateChanged = previous.BitrateKbps != tuning.BitrateKbps ||
			previous.RateControl != tuning.RateControl || previous.GOP != tuning.GOP || previous.MaxReencode != tuning.MaxReencode
		performanceChanged = previous.PerformanceMode != tuning.PerformanceMode
		return nil
	}, func(c *Config) error {
		if rateChanged {
			return applyRateControl(c.Video.Tuning)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if performanceChanged {
		syncEncoderClock()
	}
	if session != nil {
		return session.videoSender.Configure(tuning, session.playout)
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
		Duration:  currentConfig().Video.SleepAfterSec,
	}
}

func rpcSetVideoSleepMode(duration int) error {
	if duration < 0 {
		duration = -1 // disable
	}

	// The active session restarts the ticker on disconnect.
	return updateConfig(func(c *Config) error {
		c.Video.SleepAfterSec = duration
		return nil
	})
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
	config := currentConfig()
	if !nativeInstance.VideoSleepModeSupported() {
		return
	}

	var duration time.Duration

	if config.Video.SleepAfterSec == 0 {
		duration = defaultVideoSleepModeDuration
	} else if config.Video.SleepAfterSec > 0 {
		duration = time.Duration(config.Video.SleepAfterSec) * time.Second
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
