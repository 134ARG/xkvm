package kvm

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestRPCParams(t *testing.T) {
	useTestConfig(t, t.TempDir())
	for _, tc := range []struct{ method, params string }{
		{"getVFDConfig", `{"extra":1}`},
		{"setKeyboardLayout", `{}`},
		{"setKeyboardLayout", `{"layout":null}`},
		{"setKeyboardLayout", `{"layout":"en","extra":1}`},
		{"setKeyboardLayout", `{"wrong":"en"}`},
		{"setKeyboardLayout", `["en"]`},
		{"setKeyboardLayout", `null`},
		{"setGPIOConfig", `{"gpioConfig":{"power":{"bad_key":true}}}`},
		{"setVideoTuning", `{"settings":{"gop":1.5}}`},
		{"setVideoTuning", `{"settings":{"unknown":true}}`},
		{"wheelReport", `{"wheelY":128}`},
		{"relMouseReport", `{"dx":-129,"dy":0,"buttons":1}`},
		{"absMouseReport", `{"x":0,"y":0,"buttons":-1}`},
		{"keyboardReport", `{"modifier":1.9,"keys":[]}`},
		{"keyboardReport", `{"modifier":0,"keys":[256]}`},
		{"keyboardReport", `{"modifier":0,"keys":[null]}`},
		{"keyboardReport", `{"modifier":0,"keys":"AA=="}`},
	} {
		if _, err := rpcHandlers[tc.method].invoke([]byte(tc.params)); err == nil || err.Code != -32602 {
			t.Errorf("%s %s: expected invalid params, got %v", tc.method, tc.params, err)
		}
	}
	var size int64
	receive := command("size", func(n int64) error { size = n; return nil })
	if _, err := receive(rpcParams{"size": json.RawMessage("9007199254740993")}); err != nil || size != 9007199254740993 {
		t.Fatal("lost integer precision", size, err)
	}
	broken := rpcMethod{call: action(func() error { panic("test") })}
	if _, err := broken.invoke(nil); err == nil || err.Code != -32603 {
		t.Fatal(err)
	}
	rejected := rpcMethod{call: action(func() error { return errors.New("test") })}
	if _, err := rejected.invoke(nil); err == nil || err.Code != -32000 || err.Data != "test" {
		t.Fatal(err)
	}
}

func TestRPCWriteOrder(t *testing.T) {
	s := &Session{done: make(chan struct{}), rpcWrites: make(chan rpcRequest, 8)}
	old := currentSessionPtr.Swap(s)
	defer currentSessionPtr.Store(old)
	entered := make(chan struct{})
	unblock := make(chan struct{})
	observed := make(chan string, 8)
	write := func(v string) error {
		if v == "first" {
			close(entered)
			<-unblock
		}
		observed <- v
		return nil
	}
	rpcHandlers["testWrite"] = rpcMethod{rpcWrite, command("value", write)}
	rpcHandlers["testInput"] = rpcMethod{rpcInput, command("value", write)}
	defer delete(rpcHandlers, "testWrite")
	defer delete(rpcHandlers, "testInput")
	exited := make(chan struct{})
	go func() { defer close(exited); s.runRPCWrites() }()
	submit := func(method, v string) {
		s.routeRPC(rpcRequest{Method: method, Params: json.RawMessage(`{"value":"` + v + `"}`)})
	}
	submit("testWrite", "first")
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker not started")
	}
	submit("testWrite", "second")
	submit("testWrite", "third")
	submit("testInput", "key")
	close(unblock)
	for _, want := range []string{"key", "first", "second", "third"} {
		select {
		case got := <-observed:
			if got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("missing", want)
		}
	}
	currentSessionPtr.Store(nil)
	submit("testWrite", "retired")
	close(s.done)
	<-exited
	if len(observed) > 0 {
		t.Fatal("retired session executed a write")
	}
}

// Exercise the real request/response channel before exercising session handoff.
func testRPCWire(t *testing.T, rpc *webrtc.DataChannel, replies <-chan []byte) {
	t.Helper()
	for _, tc := range []struct {
		request, id string
		code        int
		result      string
	}{
		{`{`, "null", -32700, ""},
		{`{"method":"getDeviceID","id":1}`, "null", -32600, ""},
		{`{"jsonrpc":"2.0","method":"missing","id":"foo"}`, `"foo"`, -32601, ""},
		{`{"jsonrpc":"2.0","method":"setKeyboardLayout","params":{"layout":null},"id":2}`, "2", -32602, ""},
		{`{"jsonrpc":"2.0","method":"setKeyboardLayout","params":{"layout":"us"}}`, "", 0, ""},
		{`{"jsonrpc":"2.0","method":"setKeyboardLayout","params":{"layout":"uk"},"id":9007199254740993}`, "9007199254740993", 0, "null"},
		{`{"jsonrpc":"2.0","method":"getKeyboardLayout","id":0}`, "0", 0, `"uk"`},
	} {
		if err := rpc.SendText(tc.request); err != nil {
			t.Fatal(err)
		}
		if tc.id == "" {
			continue
		}
		select {
		case raw := <-replies:
			var r struct {
				JSONRPC    string
				ID, Result json.RawMessage
				Error      rpcError
			}
			if err := json.Unmarshal(raw, &r); err != nil || r.JSONRPC != "2.0" || string(r.ID) != tc.id || r.Error.Code != tc.code || string(r.Result) != tc.result {
				t.Fatalf("request %s got %s (%v)", tc.request, raw, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no reply", tc.request)
		}
	}
}
