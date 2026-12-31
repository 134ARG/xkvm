package native

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Stand in for the board with the same inherited sockets and ready handshake.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "-subcomponent=native" {
		control, err := inheritedSocket(controlFD, "control")
		if err != nil {
			panic(err)
		}
		dec := json.NewDecoder(control)
		var req command
		if dec.Decode(&req) != nil || req.Op != "init" {
			os.Exit(1)
		}
		if err := json.NewEncoder(control).Encode(reply{Ready: true, State: &VideoState{Ready: true, Streaming: VideoStreamingStatusActive}}); err != nil {
			panic(err)
		}
		// The first stop command simulates an unexpected SDK exit.
		if dec.Decode(&req) == nil && req.Op == "stop" {
			os.Exit(23)
		}
		return
	}
	os.Exit(m.Run())
}

func TestNativeRestartThenShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	states := make(chan VideoState, 2)
	p, err := NewNativeProxy(NativeOptions{MaxRestartAttempts: 1, OnVideoStateChange: func(s VideoState) { states <- s }})
	if err != nil {
		t.Fatal(err)
	}
	var phases []string
	p.logDiagnostics = func(phase string) { phases = append(phases, phase) }
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case state := <-states:
			if !state.Ready || state.Streaming != VideoStreamingStatusActive {
				t.Fatal(state)
			}
		case <-ctx.Done():
			t.Fatal("missing initial or recovered state")
		}
		if i == 0 && p.VideoStop() == nil {
			t.Fatal("expected child exit")
		}
	}
	cancel()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("native did not stop")
	}
	if len(phases) != 1 || phases[0] != "crash" {
		t.Fatalf("expected diagnostics only for the crash: %v", phases)
	}
}
