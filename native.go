package kvm

import (
	"errors"
	"os"
	"sync"

	"github.com/134ARG/xkvm/internal/diagnostics"
	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/Masterminds/semver/v3"
	"golang.org/x/sys/unix"
)

var (
	nativeInstance native.NativeInterface
	nativeCmdLock  = sync.Mutex{}
)

func monotonicUS() uint64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return uint64(ts.Nano() / 1000)
}

func restoreNativeVideo() {
	events.Note("xkvm.native_restart", "")
	videoSessionMu.Lock()
	defer videoSessionMu.Unlock()
	if cs := getCurrentSession(); cs != nil {
		if err := applyRateControl(configuredVideoTuning()); err != nil {
			nativeLogger.Warn().Err(err).Msg("restoring rate control")
			return
		}
		if err := nativeInstance.VideoSetEncoder(cs.videoCodec); err != nil {
			nativeLogger.Warn().Err(err).Msg("restoring encoder")
			return
		}
		if getActiveSessions() > 0 {
			startSessionVideo()
		}
	}
}

func initNative(systemVersion *semver.Version, appVersion *semver.Version) {
	if failsafeModeActive {
		nativeInstance = &native.EmptyNativeInterface{}
		nativeLogger.Warn().Msg("failsafe mode active, using empty native interface")
		return
	}

	nativeLogger.Info().Msg("initializing native proxy")
	var err error
	nativeInstance, err = native.NewNativeProxy(native.NativeOptions{
		SystemVersion:        systemVersion,
		AppVersion:           appVersion,
		DefaultQualityFactor: config.VideoQualityFactor,
		MaxRestartAttempts:   config.NativeMaxRestart,
		OnNativeRestart:      restoreNativeVideo,
		OnVideoStateChange: func(state native.VideoState) {
			events.HDMI(state.Ready, state.Error, state.Width, state.Height, state.FramePerSecond)
			previous := lastVideoState.Swap(&state)
			if previous == nil || previous.Ready != state.Ready {
				videoSessionMu.Lock()
				syncEncoderClock()
				videoSessionMu.Unlock()
			}
			triggerVideoStateUpdate()
		},
		OnIndevEvent: func(event string) {
			nativeLogger.Trace().Str("event", event).Msg("indev event received")
		},
		OnRpcEvent: func(event string) {
			nativeCmdLock.Lock()
			defer nativeCmdLock.Unlock()

			nativeLogger.Trace().Str("event", event).Msg("rpc event received")
			switch event {
			case "resetConfig":
				nativeLogger.Info().Msg("Reset configuration request via native rpc event")
				err := rpcResetConfig()
				if err != nil {
					nativeLogger.Warn().Err(err).Msg("error resetting config")
				}
			case "toggleDHCPClient":
				nativeLogger.Warn().Msg("DHCP client toggle disabled - network management is read-only")
				// Don't call rpcToggleDHCPClient() - it's now disabled
			default:
				nativeLogger.Warn().Str("event", event).Msg("unknown rpc event received")
			}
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
		GetSessionInfo: func() diagnostics.SessionInfo {
			cs := getCurrentSession()
			info := diagnostics.SessionInfo{
				ActiveSessions:    getActiveSessions(),
				HasCurrentSession: cs != nil,
			}
			if cs != nil {
				sessionInfo := cs.GetDiagnosticsInfo()
				info.ICEConnectionState = sessionInfo.ICEConnectionState
				info.SignalingState = sessionInfo.SignalingState
				info.ConnectionState = sessionInfo.ConnectionState
				info.DataChannels = sessionInfo.DataChannels
			}
			return info
		},
	})
	if err != nil {
		nativeLogger.Fatal().Err(err).Msg("failed to create native proxy")
	}

	if err := nativeInstance.Start(); err != nil {
		nativeLogger.Fatal().Err(err).Msg("failed to start native proxy")
	}
	go func() {
		if err := nativeInstance.VideoSetEDID(config.EdidString); err != nil {
			nativeLogger.Warn().Err(err).Msg("error setting EDID")
		}
	}()

	if os.Getenv("XKVM_CRASH_TESTING") == "1" {
		nativeInstance.DoNotUseThisIsForCrashTestingOnly()
	}
}
