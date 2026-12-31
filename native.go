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
		if err := nativeInstance.ConfigureStream(currentConfig().Video.Tuning, cs.videoCodec, true); err != nil {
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
	nativeLogger.Info().Msg("initializing native proxy")
	proxy := native.NewNativeProxy(native.NativeOptions{
		DefaultBitrateKbps: config.Video.BitrateKbps,
		MaxRestartAttempts: config.NativeMaxRestart,
		OnReady:            restoreNativeVideo,
		OnVideoStateChange: func(state native.VideoState) {
			switch state.Phase {
			case native.VideoReady:
				events.HDMI(state.Ready, state.Error, state.Width, state.Height, state.FramePerSecond)
			case native.VideoFaulted:
				events.Note("xkvm.video_faulted", "")
			}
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
	})
	nativeInstance = proxy
	proxy.Start(ctx)
	return proxy.Wait
}
