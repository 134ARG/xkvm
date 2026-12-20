package hidrpc

import "testing"

// Keepalives must be processed on the same queue as key press/release events.
// If they land on a different queue, the per-queue consumer goroutines run
// concurrently and a keepalive can re-extend the auto-release timer after a
// key-up has already been dequeued, causing repeated keys on unstable networks.
func TestKeepAliveSharesKeyEventQueue(t *testing.T) {
	keyQueue := GetQueueIndex(TypeKeypressReport)
	keepAliveQueue := GetQueueIndex(TypeKeypressKeepAliveReport)

	if keepAliveQueue != keyQueue {
		t.Fatalf("keepalive queue (%d) must match keypress queue (%d) to preserve ordering",
			keepAliveQueue, keyQueue)
	}

	if GetQueueIndex(TypeKeyboardReport) != keyQueue {
		t.Fatalf("keyboard report queue must match keypress queue (%d)", keyQueue)
	}
}

func TestWheelAndHandshake(t *testing.T) {
	for _, v := range []byte{1, 2, 3} {
		var m Message
		if err := Unmarshal([]byte{byte(TypeHandshake), v}, &m); err != nil {
			t.Fatal(err)
		}
		reply, version, err := m.HandshakeReply()
		if err != nil || version != min(v, byte(2)) {
			t.Fatalf("version %d: %d, %v", v, version, err)
		}
		buf, err := reply.Marshal()
		if err != nil || len(buf) != 2 || buf[1] != version {
			t.Fatalf("reply %v %v", buf, err)
		}
	}
	var m Message
	if err := Unmarshal([]byte{4, 255, 127}, &m); err != nil {
		t.Fatal(err)
	}
	if y, x, err := m.WheelReport(); err != nil || y != -1 || x != 127 {
		t.Fatalf("wheel %d,%d: %v", y, x, err)
	}
	for _, data := range [][]byte{{4}, {4, 1}, {4, 0, 0, 0}, {4, 128, 0}, {3, 1, 1}} {
		if err := Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.WheelReport(); err == nil {
			t.Fatalf("accepted invalid wheel: %v", data)
		}
	}
}
