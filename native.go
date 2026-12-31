package kvm

import (
	"context"
	"errors"

	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/videostream"
	"golang.org/x/sys/unix"
)

var nativeInstance native.NativeInterface

func monotonicUS() uint64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return uint64(ts.Nano() / 1000)
}

// The child compares EDID against the driver before writing. Serialize
// restoration with settings and session handoff on both boot and restart.
func restoreNativeVideo(restarted bool) error {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	configWriteMu.Lock()
	err := nativeInstance.VideoSetEDID(currentConfig().Video.EDID)
	configWriteMu.Unlock()
	if err != nil {
		nativeLogger.Warn().Err(err).Msg("restoring HDMI EDID")
	}
	if cs := getCurrentSession(); cs != nil {
		if err := applyRateControl(currentConfig().Video.Tuning); err != nil {
			return err
		}
		if err := nativeInstance.VideoSetEncoder(cs.videoCodec); err != nil {
			return err
		}
		if err := nativeInstance.VideoStart(); err != nil {
			return err
		}
		syncEncoderClock()
	}
	if restarted {
		events.Note("xkvm.native_restart", "")
	}
	return nil
}

func initNative(ctx context.Context) func() {
	config := currentConfig()
	if failsafeModeActive {
		nativeInstance = &native.EmptyNativeInterface{}
		nativeLogger.Warn().Msg("failsafe mode active, using empty native interface")
		return func() {}
	}

	nativeLogger.Info().Msg("initializing native proxy")
	proxy, err := native.NewNativeProxy(native.NativeOptions{
		DefaultBitrateKbps: config.Video.BitrateKbps,
		MaxRestartAttempts: config.NativeMaxRestart,
		OnReady:            restoreNativeVideo,
		OnVideoStateChange: func(state native.VideoState) {
			events.HDMI(state.Ready, state.Error, state.Width, state.Height, state.FramePerSecond)
			previous := lastVideoState.Swap(&state)
			if previous == nil || previous.Ready != state.Ready {
				sessionMu.Lock()
				syncEncoderClock()
				sessionMu.Unlock()
			}
			triggerVideoStateUpdate()
		},
		OnVideoFrameReceived: func(frame videostream.Frame) {
			cs := getCurrentSession()
			if cs == nil {
				return
			}
			readUS := monotonicUS()
			packets, err := cs.videoSender.Write(frame, readUS)
			if err != nil {
				// Buffered frames from the outgoing session may arrive during a switch.
				if !errors.Is(err, videostream.ErrCodecMismatch) {
					nativeLogger.Warn().Err(err).Msg("error writing video frame")
				}
				return
			}
			if packets > 0 {
				cs.videoStats.Observe(frame, readUS, monotonicUS(), packets)
			}
		},
		GetSessionInfo: sessionDiagnostics,
	})
	if err != nil {
		nativeLogger.Fatal().Err(err).Msg("failed to create native proxy")
	}

	nativeInstance = proxy
	if err := proxy.Start(ctx); err != nil {
		if ctx.Err() != nil {
			return func() {}
		}
		nativeLogger.Fatal().Err(err).Msg("failed to start native proxy")
	}
	return proxy.Wait
}
