package kvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/134ARG/xkvm/internal/diagnostics"
	"github.com/134ARG/xkvm/internal/hidrpc"
	"github.com/134ARG/xkvm/internal/logging"
	"github.com/134ARG/xkvm/internal/usbgadget"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/pion/webrtc/v4"
	"github.com/rs/zerolog"
)

type Session struct {
	created        time.Time
	peerConnection *webrtc.PeerConnection
	videoSender    *videostream.Sender
	videoStats     videostream.Stats
	playout        videostream.Playout
	videoCodec     int32
	RPCChannel     atomic.Pointer[webrtc.DataChannel]
	HidChannel     atomic.Pointer[webrtc.DataChannel]

	rpcQueue chan webrtc.DataChannelMessage

	hidVersion               atomic.Uint32
	macroMu                  sync.Mutex
	macroCancel              context.CancelFunc
	absButtons               byte       // owned by the mouse HID queue
	lastKeepAliveArrivalTime time.Time  // Track when last keep-alive packet arrived
	lastTimerResetTime       time.Time  // Track when auto-release timer was last reset
	keepAliveJitterLock      sync.Mutex // Protect jitter compensation timing state
	hidQueue                 [4]chan hidQueueMessage
	keysDownStateQueue       chan usbgadget.KeysDownState

	rpcOpen chan struct{}
	active  chan struct{}
	done    chan struct{}
}

// The pointer is the only hardware owner. Serialize changes with video tuning
// and native recovery, but keep frame delivery off the lock.
var (
	sessionMu         sync.Mutex
	currentSessionPtr atomic.Pointer[Session]
)

func getCurrentSession() *Session { return currentSessionPtr.Load() }

func sessionDiagnostics() diagnostics.SessionInfo {
	s := getCurrentSession()
	if s == nil {
		return diagnostics.SessionInfo{}
	}
	info := diagnostics.SessionInfo{HasCurrentSession: true}
	if s.peerConnection != nil {
		pc := s.peerConnection
		info.ICEConnectionState = pc.ICEConnectionState().String()
		info.SignalingState = pc.SignalingState().String()
		info.ConnectionState = pc.ConnectionState().String()

		for _, ch := range []*webrtc.DataChannel{s.RPCChannel.Load(), s.HidChannel.Load()} {
			if ch != nil {
				info.DataChannels = append(info.DataChannels, diagnostics.DataChannelInfo{
					Label: ch.Label(), State: ch.ReadyState().String(),
				})
			}
		}
	}

	return info
}

func (s *Session) resetKeepAliveTime() {
	s.keepAliveJitterLock.Lock()
	defer s.keepAliveJitterLock.Unlock()
	s.lastKeepAliveArrivalTime = time.Time{} // Reset keep-alive timing tracking
	s.lastTimerResetTime = time.Time{}       // Reset auto-release timer tracking
}

type hidQueueMessage struct {
	webrtc.DataChannelMessage
	channel string
}

func negotiateSession(logger *zerolog.Logger, offerStr string, sendCandidate func(webrtc.ICECandidateInit)) (*Session, string, error) {
	b, err := base64.StdEncoding.DecodeString(offerStr)
	if err != nil {
		return nil, "", err
	}
	var offer webrtc.SessionDescription
	if err := json.Unmarshal(b, &offer); err != nil {
		return nil, "", err
	}
	codec, err := videostream.SelectCodec(&offer, currentConfig().Video.Codec)
	if err != nil {
		return nil, "", err
	}
	session, err := newSession(logger, codec)
	if err != nil {
		return nil, "", err
	}
	session.peerConnection.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			sendCandidate(c.ToJSON())
		}
	})
	answer, err := session.exchangeOffer(offer)
	if err != nil {
		session.close()
		return nil, "", err
	}
	session.playout = videostream.NegotiatedPlayout(&offer, session.peerConnection.LocalDescription())
	return session, answer, nil
}

// Called only after the answer was sent and the reliable RPC channel opened.
// Until then no input, video or other device resources belong to this peer.
func (s *Session) activate() error {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	select {
	case <-s.done:
		return context.Canceled
	default:
	}
	old := getCurrentSession()
	if old == s {
		return nil
	}
	// A slow negotiation on another socket must not reclaim a newer peer.
	if old != nil && old.created.After(s.created) {
		return context.Canceled
	}
	if rpc := s.RPCChannel.Load(); rpc == nil || rpc.ReadyState() != webrtc.DataChannelStateOpen {
		return context.Canceled
	}
	tuning := currentConfig().Video.Tuning
	if err := s.videoSender.Configure(tuning, s.playout); err != nil {
		return err
	}
	if err := applyRateControl(tuning); err != nil {
		return err
	}
	if err := nativeInstance.VideoSetEncoder(s.videoCodec); err != nil {
		return err
	}
	if old == nil {
		if err := nativeInstance.VideoStart(); err != nil {
			return err
		}
	} else {
		closeSerialPort(nil)
	}
	setInputOwner(s)
	close(s.active)
	syncEncoderClock()
	s.startQueues()
	if old != nil {
		close(old.done)
		// Give the notification time to drain, without retaining ownership.
		time.AfterFunc(time.Second, func() { _ = old.peerConnection.Close() })
		go writeJSONRPCEvent("otherSessionConnected", nil, old)
	}
	return nil
}

// Data channels may open in any order. Auxiliary channels must not touch
// the device while their peer is still negotiating.
func (s *Session) waitActive() bool {
	select {
	case <-s.active:
		return getCurrentSession() == s
	case <-s.done:
		return false
	}
}

func (s *Session) close() { s.finish(false) }

// Losing the signaling socket cancels negotiation, not a working RTC peer.
// Never depend on an ICE Closed callback: ICE may not even have started.
func (s *Session) finish(pendingOnly bool) {
	sessionMu.Lock()
	select {
	case <-s.done:
		sessionMu.Unlock()
		return
	default:
	}
	if getCurrentSession() == s {
		if pendingOnly {
			sessionMu.Unlock()
			return
		}
		setInputOwner(nil)
		closeSerialPort(nil)
		syncEncoderClock()
		if err := nativeInstance.VideoStop(); err != nil {
			nativeLogger.Warn().Err(err).Msg("stopping video")
		}
	}
	close(s.done)
	sessionMu.Unlock()
	_ = s.peerConnection.Close()
}

func (s *Session) exchangeOffer(offer webrtc.SessionDescription) (string, error) {
	// Set the remote SessionDescription
	if err := s.peerConnection.SetRemoteDescription(offer); err != nil {
		return "", err
	}

	// Create answer
	answer, err := s.peerConnection.CreateAnswer(nil)
	if err != nil {
		return "", err
	}

	// Sets the LocalDescription, and starts our UDP listeners
	if err = s.peerConnection.SetLocalDescription(answer); err != nil {
		return "", err
	}

	localDescription, err := json.Marshal(s.peerConnection.LocalDescription())
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(localDescription), nil
}

func (s *Session) startQueues() {
	go s.handleKeysDownStateQueue()
	for i := range s.hidQueue {
		go s.handleQueues(i)
	}
	go func() {
		for {
			select {
			case <-s.done:
				return
			case msg := <-s.rpcQueue:
				onRPCMessage(msg, s)
			}
		}
	}()
}

func (s *Session) handleQueues(index int) {
	for {
		select {
		case <-s.done:
			return
		case msg := <-s.hidQueue[index]:
			onHidMessage(msg, s)
		}
	}
}

func (s *Session) handleKeysDownStateQueue() {
	for {
		select {
		case <-s.done:
			return
		case state := <-s.keysDownStateQueue:
			s.reportHidRPCKeysDownState(state)
		}
	}
}

func (s *Session) enqueueKeysDownState(state usbgadget.KeysDownState) {
	if s == nil || s.keysDownStateQueue == nil {
		return
	}

	select {
	case s.keysDownStateQueue <- state:
	case <-s.done:
	default:
		hidRPCLogger.Warn().Msg("dropping keys down state update; queue full")
	}
}

func getOnHidMessageHandler(session *Session, scopedLogger *zerolog.Logger, channel string) func(msg webrtc.DataChannelMessage) {
	return func(msg webrtc.DataChannelMessage) {
		l := scopedLogger.With().
			Str("channel", channel).
			Int("length", len(msg.Data)).
			Logger()
		// only log data if the log level is debug or lower
		if scopedLogger.GetLevel() > zerolog.DebugLevel {
			l = l.With().Str("data", string(msg.Data)).Logger()
		}

		if msg.IsString {
			l.Warn().Msg("received string data in HID RPC message handler")
			return
		}

		if len(msg.Data) < 1 {
			l.Warn().Msg("received empty data in HID RPC message handler")
			return
		}

		l.Trace().Msg("received data in HID RPC message handler")

		// Enqueue to ensure ordered processing
		queueIndex := hidrpc.GetQueueIndex(hidrpc.MessageType(msg.Data[0]))
		if queueIndex >= len(session.hidQueue) || queueIndex < 0 {
			l.Warn().Int("queueIndex", queueIndex).Msg("received data in HID RPC message handler, but queue index not found")
			queueIndex = 3
		}

		select {
		case session.hidQueue[queueIndex] <- hidQueueMessage{DataChannelMessage: msg, channel: channel}:
		case <-session.done:
		}
	}
}

func newSession(logger *zerolog.Logger, videoCodec int32) (*Session, error) {
	webrtcSettingEngine := webrtc.SettingEngine{
		LoggerFactory: logging.GetPionDefaultLoggerFactory(),
	}

	scopedLogger := logger.With().Str("component", "webrtc").Logger()
	mediaEngine, err := videostream.MediaEngine()
	if err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(webrtcSettingEngine), webrtc.WithMediaEngine(mediaEngine))
	peerConnection, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		scopedLogger.Warn().Err(err).Msg("Failed to create PeerConnection")
		return nil, err
	}

	session := &Session{
		created:            time.Now(),
		peerConnection:     peerConnection,
		videoCodec:         videoCodec,
		rpcOpen:            make(chan struct{}),
		active:             make(chan struct{}),
		done:               make(chan struct{}),
		rpcQueue:           make(chan webrtc.DataChannelMessage, 256),
		keysDownStateQueue: make(chan usbgadget.KeysDownState, 64),
	}
	for i := range session.hidQueue {
		session.hidQueue[i] = make(chan hidQueueMessage, 256)
	}

	peerConnection.OnDataChannel(func(d *webrtc.DataChannel) {
		defer func() {
			if r := recover(); r != nil {
				scopedLogger.Error().Interface("error", r).Msg("Recovered from panic in DataChannel handler")
			}
		}()

		scopedLogger.Info().Str("label", d.Label()).Uint16("id", *d.ID()).Msg("New DataChannel")

		switch d.Label() {
		case "hidrpc", "hidrpc-unreliable-ordered", "hidrpc-unreliable-nonordered":
			if d.Label() == "hidrpc" {
				session.HidChannel.Store(d)
			}
			d.OnMessage(getOnHidMessageHandler(session, &scopedLogger, d.Label()))
		case "rpc":
			if !session.RPCChannel.CompareAndSwap(nil, d) {
				_ = d.Close()
				return
			}
			d.OnMessage(func(msg webrtc.DataChannelMessage) {
				// Enqueue to ensure ordered processing. Select on done so a
				// late message during teardown can't block or panic.
				select {
				case session.rpcQueue <- msg:
				case <-session.done:
				}
			})
			d.OnOpen(func() { close(session.rpcOpen) })
			d.OnClose(session.close)
		case "terminal":
			session.handleTerminalChannel(d)
		case "serial":
			session.handleSerialChannel(d)
		default:
			if strings.HasPrefix(d.Label(), uploadIdPrefix) && session == getCurrentSession() {
				session.handleUploadChannel(d)
			}
		}
	})

	// The hardware encoder and RTP payloader must match the selected codec.
	var mimeType string
	if videoCodec == videostream.H265 {
		mimeType = webrtc.MimeTypeH265
		scopedLogger.Info().Msg("Creating VideoTrack with H.265 codec")
	} else {
		mimeType = webrtc.MimeTypeH264
		scopedLogger.Info().Msg("Creating VideoTrack with H.264 codec")
	}

	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: mimeType}, "video", "kvm")
	if err != nil {
		scopedLogger.Warn().Err(err).Msg("Failed to create VideoTrack")
		session.close()
		return nil, err
	}

	session.videoSender = videostream.NewSender(videoCodec, track)
	rtpSender, err := peerConnection.AddTrack(track)
	if err != nil {
		scopedLogger.Warn().Err(err).Msg("Failed to add VideoTrack to PeerConnection")
		session.close()
		return nil, err
	}

	// Pion handles NACKs in its interceptors. Forward keyframe requests
	// from the active peer only, without stalling the RTCP reader on IPC.
	go func() {
		for {
			packets, _, err := rtpSender.ReadRTCP()
			if err != nil {
				return
			}
			if session == getCurrentSession() && session.videoSender.ShouldRequestIDR(packets, time.Now()) {
				go func() {
					if err := nativeInstance.VideoRequestIDR(); err != nil {
						scopedLogger.Warn().Err(err).Msg("requesting video keyframe")
					}
				}()
			}
		}
	}()

	peerConnection.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			session.close()
		}
	})
	return session, nil
}
