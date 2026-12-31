package kvm

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/pion/webrtc/v4"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog"
)

const websocketPingInterval = 15 * time.Second

var (
	metricConnectionLastPingTimestamp = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "xkvm_connection_last_ping_timestamp_seconds",
			Help: "The timestamp when the last ping response was received",
		},
		[]string{"type", "source"},
	)
	metricConnectionLastPingReceivedTimestamp = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "xkvm_connection_last_ping_received_timestamp_seconds",
			Help: "The timestamp when the last ping request was received",
		},
		[]string{"type", "source"},
	)
	metricConnectionLastPingDuration = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "xkvm_connection_last_ping_duration_seconds",
			Help: "The duration of the last ping response",
		},
		[]string{"type", "source"},
	)
	metricConnectionPingDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name: "xkvm_connection_ping_duration_seconds",
			Help: "The duration of the ping response",
			Buckets: []float64{
				0.1, 0.5, 1, 10,
			},
		},
		[]string{"type", "source"},
	)
	metricConnectionTotalPingSentCount = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "xkvm_connection_ping_sent_total",
			Help: "The total number of pings sent to the connection",
		},
		[]string{"type", "source"},
	)
	metricConnectionTotalPingReceivedCount = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "xkvm_connection_ping_received_total",
			Help: "The total number of pings received from the connection",
		},
		[]string{"type", "source"},
	)
	metricConnectionSessionRequestCount = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "xkvm_connection_session_requests_total",
			Help: "The total number of session requests received",
		},
		[]string{"type", "source"},
	)
	metricConnectionSessionRequestDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name: "xkvm_connection_session_request_duration_seconds",
			Help: "The duration of session requests",
			Buckets: []float64{
				0.1, 0.5, 1, 10,
			},
		},
		[]string{"type", "source"},
	)
	metricConnectionLastSessionRequestTimestamp = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "xkvm_connection_last_session_request_timestamp_seconds",
			Help: "The timestamp of the last session request",
		},
		[]string{"type", "source"},
	)
	metricConnectionLastSessionRequestDuration = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "xkvm_connection_last_session_request_duration",
			Help: "The duration of the last session request",
		},
		[]string{"type", "source"},
	)
)

var (
	pingMessage = []byte("ping")
	pongMessage = []byte("pong")
)

func handleWebRTCSignal(c *gin.Context) {
	source := c.ClientIP()

	scopedLogger := websocketLogger.With().
		Str("component", "websocket").
		Str("source", source).
		Str("sourceType", "local").
		Str("connectionID", uuid.New().String()).
		Logger()

	wsOptions := &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Allow connections from any origin
		OnPingReceived: func(ctx context.Context, payload []byte) bool {
			scopedLogger.Debug().Bytes("payload", payload).Msg("ping frame received")

			metricConnectionTotalPingReceivedCount.WithLabelValues("local", source).Inc()
			metricConnectionLastPingReceivedTimestamp.WithLabelValues("local", source).SetToCurrentTime()

			return true
		},
	}

	wsCon, err := websocket.Accept(c.Writer, c.Request, wsOptions)
	if err != nil {
		scopedLogger.Warn().Err(err).Msg("websocket upgrade failed")
		return
	}
	defer wsCon.Close(websocket.StatusNormalClosure, "")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := wsjson.Write(ctx, wsCon, gin.H{"type": "device-metadata", "data": gin.H{"deviceVersion": builtAppVersion}}); err != nil {
		scopedLogger.Warn().Err(err).Msg("failed to send device metadata")
		return
	}

	go pingWebRTCSignal(ctx, cancel, wsCon, source, &scopedLogger)
	handleWebRTCSignalMessages(ctx, wsCon, source, &scopedLogger)
}

func pingWebRTCSignal(ctx context.Context, cancel context.CancelFunc, wsCon *websocket.Conn, source string, l *zerolog.Logger) {
	ticker := time.NewTicker(websocketPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		// set the timer for the ping duration
		timer := prometheus.NewTimer(prometheus.ObserverFunc(func(v float64) {
			metricConnectionLastPingDuration.WithLabelValues("local", source).Set(v)
			metricConnectionPingDuration.WithLabelValues("local", source).Observe(v)
		}))

		l.Trace().Msg("sending ping frame")
		err := wsCon.Ping(ctx)
		if err != nil {
			l.Warn().Str("error", err.Error()).Msg("websocket ping error")
			cancel()
			return
		}

		// dont use `defer` here because we want to observe the duration of the ping
		duration := timer.ObserveDuration()

		metricConnectionTotalPingSentCount.WithLabelValues("local", source).Inc()
		metricConnectionLastPingTimestamp.WithLabelValues("local", source).SetToCurrentTime()

		l.Trace().Str("duration", duration.String()).Msg("received pong frame")
	}
}

func handleWebRTCSignalMessages(ctx context.Context, wsCon *websocket.Conn, source string, l *zerolog.Logger) {
	// Candidates belong to this socket and this offer, never the hardware owner.
	var peer *Session
	var offerID string
	cancelPending := func() {
		if peer != nil {
			peer.finish(true)
			peer = nil
		}
	}
	defer cancelPending()
	for {
		typ, msg, err := wsCon.Read(ctx)
		if err != nil {
			l.Debug().Err(err).Msg("signaling connection closed")
			return
		}
		if typ != websocket.MessageText {
			// ignore non-text messages
			continue
		}

		var message struct {
			Type string          `json:"type"`
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		}

		if bytes.Equal(msg, pingMessage) {
			l.Info().Str("message", string(msg)).Msg("ping message received")
			err = wsCon.Write(ctx, websocket.MessageText, pongMessage)
			if err != nil {
				l.Warn().Str("error", err.Error()).Msg("unable to write pong message")
				return
			}

			metricConnectionTotalPingReceivedCount.WithLabelValues("local", source).Inc()
			metricConnectionLastPingReceivedTimestamp.WithLabelValues("local", source).SetToCurrentTime()

			continue
		}

		err = json.Unmarshal(msg, &message)
		if err != nil {
			l.Warn().Str("error", err.Error()).Msg("unable to parse ws message")
			continue
		}

		if message.Type == "offer" {
			l.Info().Msg("new session request received")
			var offer struct {
				SD string `json:"sd"`
			}
			err = json.Unmarshal(message.Data, &offer)
			if err != nil {
				l.Warn().Str("error", err.Error()).Msg("unable to parse session request data")
				continue
			}

			metricConnectionSessionRequestCount.WithLabelValues("local", source).Inc()
			metricConnectionLastSessionRequestTimestamp.WithLabelValues("local", source).SetToCurrentTime()
			cancelPending()
			offerID = message.ID
			peer, err = handleSessionRequest(ctx, wsCon, offerID, offer.SD, source, l)
			if err != nil {
				l.Warn().Str("error", err.Error()).Msg("error starting new session")
				continue
			}
		} else if message.Type == "new-ice-candidate" {
			var candidate webrtc.ICECandidateInit

			if err := json.Unmarshal(message.Data, &candidate); err != nil {
				l.Warn().Str("error", err.Error()).Msg("unable to parse incoming ICE candidate data")
				continue
			}

			if candidate.Candidate == "" {
				l.Warn().Msg("empty incoming ICE candidate, skipping")
				continue
			}

			if peer == nil || message.ID != offerID {
				continue
			}

			if err = peer.peerConnection.AddICECandidate(candidate); err != nil {
				l.Warn().Str("error", err.Error()).Msg("failed to add incoming ICE candidate to our peer connection")
			}
		}
	}
}

func handleSessionRequest(
	ctx context.Context,
	c *websocket.Conn,
	id, offer string,
	source string,
	scopedLogger *zerolog.Logger,
) (*Session, error) {
	timer := prometheus.NewTimer(prometheus.ObserverFunc(func(v float64) {
		metricConnectionLastSessionRequestDuration.WithLabelValues("local", source).Set(v)
		metricConnectionSessionRequestDuration.WithLabelValues("local", source).Observe(v)
	}))
	defer timer.ObserveDuration()

	sendError := func(err error) {
		_ = wsjson.Write(ctx, c, gin.H{"id": id, "error": err.Error()})
	}
	session, sd, err := negotiateSession(scopedLogger, offer, func(candidate webrtc.ICECandidateInit) {
		if err := wsjson.Write(ctx, c, gin.H{"type": "new-ice-candidate", "id": id, "data": candidate}); err != nil && ctx.Err() == nil {
			scopedLogger.Warn().Err(err).Msg("sending ICE candidate")
		}
	})
	if err != nil {
		sendError(err)
		return nil, err
	}
	if err := wsjson.Write(ctx, c, gin.H{"type": "answer", "id": id, "data": sd}); err != nil {
		session.close()
		return nil, err
	}
	// Keep reading trickle ICE on this socket while the data channels open.
	go func() {
		select {
		case <-session.done:
			return
		case <-ctx.Done():
			session.finish(true)
			return
		case <-time.After(15 * time.Second):
			session.close()
			sendError(context.DeadlineExceeded)
			return
		case <-session.rpcOpen:
		}
		if err := session.activate(); err != nil {
			session.close()
			if err != context.Canceled {
				sendError(err)
			}
			return
		}
		scopedLogger.Info().Int32("codec", session.videoCodec).Msg("session activated")
		writeJSONRPCEvent("videoInputState", currentVideoState(), session)
		status := currentUSBStatus()
		writeJSONRPCEvent("usbState", status.Host, session)
		writeJSONRPCEvent("usbStatus", status, session)
		notifyFailsafeMode(session)
	}()
	return session, nil
}
