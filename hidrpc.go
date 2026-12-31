package kvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/134ARG/xkvm/internal/hidrpc"
	"github.com/134ARG/xkvm/internal/usbgadget"
	"github.com/rs/zerolog"
)

func handleHidRPCMessage(message hidrpc.Message, session *Session, channel string) {
	if message.Type() != hidrpc.TypeKeyboardMacroReport && message.Type() != hidrpc.TypeHandshake {
		if !session.beginInput() {
			return
		}
		defer session.endInput()
	}
	// Check if HID operations are suspended during USB reconfiguration
	if message.Type() != hidrpc.TypeHandshake && gadget != nil && gadget.IsHidSuspended() {
		hidRPCLogger.Debug().Msg("HID operations suspended during USB reconfiguration, skipping message")
		return
	}

	var rpcErr error

	switch message.Type() {
	case hidrpc.TypeHandshake:
		reply, version, err := message.HandshakeReply()
		hid := session.HidChannel.Load()
		if err != nil || hid == nil || channel != "hidrpc" || getCurrentSession() != session {
			return
		}
		message, err := reply.Marshal()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to marshal handshake message")
			return
		}
		if err := hid.Send(message); err != nil {
			logger.Warn().Err(err).Msg("failed to send handshake message")
			return
		}
		session.hidVersion.Store(uint32(version))
	case hidrpc.TypeKeypressReport, hidrpc.TypeKeyboardReport:
		rpcErr = handleHidRPCKeyboardInput(message)
	case hidrpc.TypeKeyboardMacroReport:
		keyboardMacroReport, err := message.KeyboardMacroReport()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to get keyboard macro report")
			return
		}
		rpcErr = session.executeKeyboardMacro(keyboardMacroReport.Steps)
	case hidrpc.TypeCancelKeyboardMacroReport:
		session.cancelMacro()
		return
	case hidrpc.TypeKeypressKeepAliveReport:
		rpcErr = handleHidRPCKeypressKeepAlive(session)
	case hidrpc.TypePointerReport:
		pointerReport, err := message.PointerReport()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to get pointer report")
			return
		}
		// A late movement on the lossy channel must never re-press a
		// button after the corresponding reliable release.
		if !session.acceptsPointer(channel, pointerReport.Button) {
			return
		}
		rpcErr = rpcAbsMouseReport(pointerReport.X, pointerReport.Y, pointerReport.Button)
		if rpcErr == nil {
			session.absButtons = pointerReport.Button
		}
	case hidrpc.TypeWheelReport:
		if session.hidVersion.Load() < 2 {
			return
		}
		y, x, err := message.WheelReport()
		if err != nil {
			rpcErr = err
			break
		}
		rpcErr = scrollMouse(y, x)
	case hidrpc.TypeMouseReport:
		mouseReport, err := message.MouseReport()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to get mouse report")
			return
		}
		rpcErr = rpcRelMouseReport(mouseReport.DX, mouseReport.DY, mouseReport.Button)
	default:
		logger.Warn().Uint8("type", uint8(message.Type())).Msg("unknown HID RPC message type")
	}

	if rpcErr != nil {
		logHidRPCError(rpcErr)
	}
}

// v1 sent every absolute report on the lossy channel. In v2 the first
// report and every change of button state are sent reliably.
func (s *Session) acceptsPointer(channel string, buttons byte) bool {
	return s.hidVersion.Load() < 2 || channel == "hidrpc" || buttons == s.absButtons
}

var (
	hidRPCErrorSuppressionLock sync.Mutex
	hidRPCErrorSuppression     = map[string]int{}
)

func logHidRPCError(err error) {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		const every = 10

		key := err.Error()
		hidRPCErrorSuppressionLock.Lock()
		hidRPCErrorSuppression[key]++
		count := hidRPCErrorSuppression[key]
		hidRPCErrorSuppressionLock.Unlock()

		if count%every != 1 {
			return
		}

		logger.Warn().
			Err(err).
			Int("count", count).
			Int("sample_rate", every).
			Msg("failed to handle HID RPC message")
		return
	}

	logger.Warn().Err(err).Msg("failed to handle HID RPC message")
}

func onHidMessage(msg hidQueueMessage, session *Session) {
	data := msg.Data

	scopedLogger := hidRPCLogger.With().
		Str("channel", msg.channel).
		Bytes("data", data).
		Logger()
	scopedLogger.Debug().Msg("HID RPC message received")

	if len(data) < 1 {
		scopedLogger.Warn().Int("length", len(data)).Msg("received empty data in HID RPC message handler")
		return
	}

	var message hidrpc.Message

	if err := hidrpc.Unmarshal(data, &message); err != nil {
		scopedLogger.Warn().Err(err).Msg("failed to unmarshal HID RPC message")
		return
	}

	if scopedLogger.GetLevel() <= zerolog.DebugLevel {
		scopedLogger = scopedLogger.With().Str("descr", message.String()).Logger()
	}

	t := time.Now()

	// The queues already run independently. Starting a goroutine per
	// report would let a timed-out write outlive its position in the queue.
	handleHidRPCMessage(message, session, msg.channel)
	scopedLogger.Debug().Dur("duration", time.Since(t)).Msg("HID RPC message handled")
}

// Tunables
// Keep in mind
// macOS default: 15 * 15 = 225ms https://discussions.apple.com/thread/1316947?sortBy=rank
// Linux default: 250ms https://man.archlinux.org/man/kbdrate.8.en
// Windows default: 1s `HKEY_CURRENT_USER\Control Panel\Accessibility\Keyboard Response\AutoRepeatDelay`

const expectedRate = 50 * time.Millisecond       // expected keepalive interval
const maxLateness = 50 * time.Millisecond        // max jitter we'll tolerate OR jitter budget
const baseExtension = expectedRate + maxLateness // 100ms extension on perfect tick

const maxStaleness = 225 * time.Millisecond // discard ancient packets outright

func handleHidRPCKeypressKeepAlive(session *Session) error {
	session.keepAliveJitterLock.Lock()
	defer session.keepAliveJitterLock.Unlock()

	now := time.Now()

	// 1) Staleness guard: ensures packets that arrive far beyond the life of a valid key hold
	// (e.g. after a network stall, retransmit burst, or machine sleep) are ignored outright.
	// This prevents “zombie” keepalives from reviving a key that should already be released.
	if !session.lastTimerResetTime.IsZero() && now.Sub(session.lastTimerResetTime) > maxStaleness {
		return nil
	}

	validTick := true
	timerExtension := baseExtension

	if !session.lastKeepAliveArrivalTime.IsZero() {
		timeSinceLastTick := now.Sub(session.lastKeepAliveArrivalTime)
		lateness := timeSinceLastTick - expectedRate

		if lateness > 0 {
			if lateness <= maxLateness {
				// --- Small lateness (within jitterBudget) ---
				// This is normal jitter (e.g., Wi-Fi contention).
				// We still accept the tick, but *reduce the extension*
				// so that the total hold time stays aligned with REAL client side intent.
				timerExtension -= lateness
			} else {
				// --- Large lateness (beyond jitterBudget) ---
				// This is likely a retransmit stall or ordering delay.
				// We reject the tick entirely and DO NOT extend,
				// so the auto-release still fires on time.
				validTick = false
			}
		}
	}

	if !validTick {
		return nil
	}
	// Only valid ticks update our state and extend the timer.
	session.lastKeepAliveArrivalTime = now
	session.lastTimerResetTime = now
	if gadget != nil {
		gadget.DelayAutoReleaseWithDuration(timerExtension)
	}

	// On a miss: do not advance any state — keeps baseline stable.
	return nil
}

func handleHidRPCKeyboardInput(message hidrpc.Message) error {
	switch message.Type() {
	case hidrpc.TypeKeypressReport:
		keypressReport, err := message.KeypressReport()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to get keypress report")
			return err
		}
		return rpcKeypressReport(keypressReport.Key, keypressReport.Press)
	case hidrpc.TypeKeyboardReport:
		keyboardReport, err := message.KeyboardReport()
		if err != nil {
			logger.Warn().Err(err).Msg("failed to get keyboard report")
			return err
		}
		return rpcKeyboardReport(keyboardReport.Modifier, keyboardReport.Keys)
	}

	return fmt.Errorf("unknown HID RPC message type: %d", message.Type())
}

func reportHidRPC(params any, session *Session) {
	if session == nil {
		logger.Warn().Msg("session is nil, skipping reportHidRPC")
		return
	}

	hid := session.HidChannel.Load()
	if session.hidVersion.Load() == 0 || hid == nil {
		logger.Warn().
			Bool("hidRPCAvailable", session.hidVersion.Load() != 0).
			Bool("HidChannel", hid != nil).
			Msg("HID RPC is not available, skipping reportHidRPC")
		return
	}

	var (
		message []byte
		err     error
	)
	switch params := params.(type) {
	case usbgadget.KeyboardState:
		message, err = hidrpc.NewKeyboardLedMessage(params).Marshal()
	case usbgadget.KeysDownState:
		message, err = hidrpc.NewKeydownStateMessage(params).Marshal()
	case hidrpc.KeyboardMacroState:
		message, err = hidrpc.NewKeyboardMacroStateMessage(params.State, params.IsPaste).Marshal()
	default:
		err = fmt.Errorf("unknown HID RPC message type: %T", params)
	}

	if err != nil {
		logger.Warn().Err(err).Msg("failed to marshal HID RPC message")
		return
	}

	if message == nil {
		logger.Warn().Msg("failed to marshal HID RPC message")
		return
	}

	if err := hid.Send(message); err != nil {
		if errors.Is(err, io.ErrClosedPipe) {
			logger.Debug().Err(err).Msg("HID RPC channel closed, skipping reportHidRPC")
			return
		}
		logger.Warn().Err(err).Msg("failed to send HID RPC message")
	}
}

func (s *Session) reportHidRPCKeyboardLedState(state usbgadget.KeyboardState) {
	if s.hidVersion.Load() == 0 {
		writeJSONRPCEvent("keyboardLedState", state, s)
	}
	reportHidRPC(state, s)
}

func (s *Session) reportHidRPCKeysDownState(state usbgadget.KeysDownState) {
	if s.hidVersion.Load() == 0 {
		usbLogger.Debug().Interface("state", state).Msg("reporting keys down state")
		writeJSONRPCEvent("keysDownState", state, s)
	}
	usbLogger.Debug().Interface("state", state).Msg("reporting keys down state, calling reportHidRPC")
	reportHidRPC(state, s)
}

func (s *Session) reportHidRPCKeyboardMacroState(state hidrpc.KeyboardMacroState) {
	if s.hidVersion.Load() == 0 {
		writeJSONRPCEvent("keyboardMacroState", state, s)
	}
	reportHidRPC(state, s)
}

func rpcGetKeyboardLayout() string { return currentConfig().Keyboard.Layout }

func rpcSetKeyboardLayout(layout string) error {
	return updateConfig(func(c *Config) error {
		c.Keyboard.Layout = layout
		return nil
	})
}

func getKeyboardMacros() []KeyboardMacro {
	return cloneMacros(currentConfig().Keyboard.Macros)
}

func setKeyboardMacros(input []KeyboardMacro) error {
	if input == nil || len(input) > MaxMacrosPerDevice {
		return fmt.Errorf("expected up to %d keyboard macros", MaxMacrosPerDevice)
	}
	macros := cloneMacros(input)
	for i := range macros {
		macro := &macros[i]
		if macro.ID == "" {
			macro.ID = fmt.Sprintf("macro-%d", time.Now().UnixNano())
		}
		if err := macro.Validate(); err != nil {
			return fmt.Errorf("invalid macro at index %d: %w", i, err)
		}
	}
	return updateConfig(func(c *Config) error { c.Keyboard.Macros = macros; return nil })
}

// Only the ordered keyboard queue starts macros. The separate cancel queue
// can interrupt a delay, and retiring this session cancels the same context.
func (s *Session) executeKeyboardMacro(macro []hidrpc.KeyboardMacroStep) error {
	if !s.beginInput() {
		return context.Canceled
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.macroMu.Lock()
	s.macroCancel = cancel
	s.macroMu.Unlock()
	s.endInput()
	defer func() {
		cancel()
		s.macroMu.Lock()
		s.macroCancel = nil
		s.macroMu.Unlock()
	}()
	s.reportHidRPCKeyboardMacroState(hidrpc.KeyboardMacroState{State: true, IsPaste: true})
	defer s.reportHidRPCKeyboardMacroState(hidrpc.KeyboardMacroState{IsPaste: true})
	for _, step := range macro {
		if !s.beginInput() {
			return context.Canceled
		}
		err := ctx.Err()
		if err == nil {
			err = rpcKeyboardReport(step.Modifier, step.Keys)
		}
		s.endInput()
		if err != nil && ctx.Err() == nil {
			return err
		}
		select {
		case <-time.After(time.Duration(step.Delay) * time.Millisecond):
		case <-ctx.Done():
			if s.beginInput() {
				_ = rpcKeyboardReport(0, keyboardClearStateKeys)
				s.endInput()
			}
			return ctx.Err()
		}
	}
	return nil
}

var keyboardClearStateKeys = make([]byte, hidrpc.HidKeyBufferSize)
