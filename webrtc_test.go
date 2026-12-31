package kvm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
	"github.com/pion/webrtc/v4"
	"github.com/rs/zerolog"
	"go.bug.st/serial"
)

func TestEarlySessionClose(t *testing.T) {
	logger := zerolog.Nop()
	s, err := newSession(&logger, videostream.H264)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.exchangeOffer(webrtc.SessionDescription{}); err == nil {
		t.Fatal("expected offer to fail before ICE starts")
	}
	s.close()
	s.close()
	select {
	case <-s.done:
	default:
		t.Fatal("session still waiting for ICE after failed negotiation")
	}
	if s.activate() != context.Canceled || s.peerConnection.ConnectionState() != webrtc.PeerConnectionStateClosed {
		t.Fatal("closed peer was not retired")
	}
}

type testSerialPort struct {
	serial.Port
	closed bool
}

func (p *testSerialPort) Close() error { p.closed = true; return nil }

func TestSerialChannelOwnership(t *testing.T) {
	old, next := &webrtc.DataChannel{}, &webrtc.DataChannel{}
	p := &testSerialPort{}
	port, portOwner = p, next
	defer closeSerialPort(nil)
	closeSerialPort(old)
	if p.closed || port != p {
		t.Fatal("old channel closed new port")
	}
	closeSerialPort(next)
	if !p.closed || port != nil {
		t.Fatal("port not released")
	}
}

// Real Pion peers and WebSockets; only the board hardware is stubbed.
func TestSessionTakeover(t *testing.T) {
	useTestConfig(t, t.TempDir())
	dev := &rateTestDevice{}
	previous := nativeInstance
	nativeInstance = dev
	t.Cleanup(func() {
		if s := getCurrentSession(); s != nil {
			s.close()
		}
		nativeInstance = previous
	})
	router := gin.New()
	router.GET("/", handleWebRTCSignal)
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	first, pc, replaced := connectPeer(t, ctx, url, "one", nil)
	testRTCUpload(t, ctx, pc, "complete", 3)
	testRTCUpload(t, ctx, pc, "partial", 6)
	next, _, _ := connectPeer(t, ctx, url, "two", first)
	select {
	case <-replaced:
	case <-ctx.Done():
		t.Fatal("old peer not notified")
	}
	first.close()
	if first.beginInput() {
		first.endInput()
		t.Fatal("retired peer can send input")
	}
	if getCurrentSession() != next || !next.beginInput() {
		t.Fatal("late close displaced active peer")
	}
	next.endInput()
	next.close()
	next.close()
	if dev.starts != 1 || dev.stops != 1 || dev.calls != 2 || getCurrentSession() != nil {
		t.Fatalf("starts=%d stops=%d configurations=%d", dev.starts, dev.stops, dev.calls)
	}
}

// Wait for answer and trickled candidates; hold back SetRemoteDescription
// to verify that SDP alone does not transfer hardware ownership.
func connectPeer(t *testing.T, ctx context.Context, url, id string, old *Session) (*Session, *webrtc.PeerConnection, <-chan struct{}) {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	var meta struct{ Type string }
	if err = wsjson.Read(ctx, ws, &meta); err != nil || meta.Type != "device-metadata" {
		t.Fatal(meta, err)
	}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	rpc, err := pc.CreateDataChannel("rpc", nil)
	if err != nil {
		t.Fatal(err)
	}
	ready, replaced := make(chan struct{}, 1), make(chan struct{}, 1)
	replies := make(chan []byte, 8)
	rpc.OnMessage(func(m webrtc.DataChannelMessage) {
		var event JSONRPCEvent
		if json.Unmarshal(m.Data, &event) != nil {
			return
		}
		switch event.Method {
		case "":
			replies <- m.Data
		case "usbState":
			ready <- struct{}{}
		case "otherSessionConnected":
			replaced <- struct{}{}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	data, _ := json.Marshal(pc.LocalDescription())
	sd := base64.StdEncoding.EncodeToString(data)
	if old != nil {
		// A failed answer must not replace a working peer.
		closed, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = closed.CloseNow()
		logger := zerolog.Nop()
		if _, err = handleSessionRequest(ctx, closed, id, sd, "test", &logger); err == nil || getCurrentSession() != old {
			t.Fatal("failed answer displaced current session")
		}
	}
	if err = wsjson.Write(ctx, ws, gin.H{"id": id, "type": "offer", "data": gin.H{"sd": sd}}); err != nil {
		t.Fatal(err)
	}
	var answer webrtc.SessionDescription
	var candidates []webrtc.ICECandidateInit
	for answer.SDP == "" || len(candidates) == 0 {
		var msg struct {
			Type, ID, Error string
			Data            json.RawMessage
		}
		if err = wsjson.Read(ctx, ws, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.ID != id || msg.Error != "" {
			t.Fatal(msg.ID, msg.Error)
		}
		switch msg.Type {
		case "answer":
			var encoded []byte
			if err = json.Unmarshal(msg.Data, &encoded); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(encoded, &answer); err != nil {
				t.Fatal(err)
			}
		case "new-ice-candidate":
			var c webrtc.ICECandidateInit
			if err = json.Unmarshal(msg.Data, &c); err != nil {
				t.Fatal(err)
			}
			candidates = append(candidates, c)
		}
	}
	if getCurrentSession() != old {
		t.Fatal("answer alone took ownership")
	}
	if err = pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	for _, c := range candidates {
		if err = pc.AddICECandidate(c); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("missing initial RPC state", ctx.Err())
	}
	owner := getCurrentSession()
	if owner == nil || owner == old {
		t.Fatal("RPC peer did not take ownership")
	}
	if old == nil {
		testRPCWire(t, rpc, replies)
	}
	return owner, pc, replaced
}

func testRTCUpload(t *testing.T, ctx context.Context, pc *webrtc.PeerConnection, name string, size int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	file, err := os.Create(path + ".incomplete")
	if err != nil {
		t.Fatal(err)
	}
	id := uploadIdPrefix + name
	pendingUploadsMutex.Lock()
	pendingUploads[id] = pendingUpload{File: file, Size: size}
	pendingUploadsMutex.Unlock()
	d, err := pc.CreateDataChannel(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.OnOpen(func() { _ = d.Send([]byte("abc")); _ = d.Close() })
	for {
		pendingUploadsMutex.Lock()
		_, pending := pendingUploads[id]
		pendingUploadsMutex.Unlock()
		if !pending {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("upload not released", name)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if size > 3 {
		path += ".incomplete"
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "abc" {
		t.Fatal(name, err, string(data))
	}
}
