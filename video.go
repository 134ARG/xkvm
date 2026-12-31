package kvm

import (
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/vencclock"
	"github.com/134ARG/xkvm/internal/videostream"
)

// Owned by the parent app so a native crash cannot overwrite the original floor.
var encoderClock = vencclock.New("/sys/class/devfreq/fdf40000.rkvenc", "/run/xkvm-venc-floor")

// Call with sessionMu held. Missing devfreq must not block video.
func syncEncoderClock() {
	enabled := getCurrentSession() != nil && currentVideoState().Ready && currentConfig().Video.PerformanceMode
	if err := encoderClock.Set(enabled); err != nil {
		nativeLogger.Warn().Err(err).Msg("could not update VENC frequency floor")
	}
}

var lastVideoState atomic.Pointer[native.VideoState]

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
func rpcSetVideoTuning(settings json.RawMessage) error {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	session := getCurrentSession()
	var rateChanged, performanceChanged bool
	var tuning videostream.Tuning
	err := updateDeviceConfig(func(c *Config) error {
		// Merge the patch into a private copy, including the nullable playout hint.
		previous := currentConfig().Video.Tuning
		if err := decodeRPCFields(settings, &c.Video.Tuning); err != nil {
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

func rpcGetEDID() (string, error) { return nativeInstance.VideoGetEDID() }

func rpcSetEDID(edid string) error {
	if edid == "" {
		logger.Info().Msg("Restoring EDID to default")
	} else {
		logger.Info().Str("edid", edid).Msg("Setting EDID")
	}
	return updateDeviceConfig(func(next *Config) error {
		next.Video.EDID = edid
		return nil
	}, func(c *Config) error { return nativeInstance.VideoSetEDID(c.Video.EDID) })
}

func rpcGetVideoLogStatus() (string, error) {
	return nativeInstance.VideoLogStatus()
}
