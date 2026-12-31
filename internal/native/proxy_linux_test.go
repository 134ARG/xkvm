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
	t.Setenv("XKVM_DISABLE_VIDEO", "")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	states := make(chan VideoState, 12)
	p := NewNativeProxy(NativeOptions{MaxRestartAttempts: 1, OnVideoStateChange: func(s VideoState) { states <- s }})
	p.Start(ctx)
	want := func(phase string) {
		t.Helper()
		select {
		case state := <-states:
			if state.Phase != phase || (phase == VideoReady && (!state.Ready || state.Streaming != VideoStreamingStatusActive)) {
				t.Fatal(state)
			}
		case <-ctx.Done():
			t.Fatal("missing video state", phase)
		}
	}
	want(VideoRecovering)
	want(VideoReady)
	if p.VideoStop() == nil {
		t.Fatal("expected child exit")
	}
	want(VideoRecovering)
	want(VideoReady)
	if p.VideoStop() == nil {
		t.Fatal("expected another child exit")
	}
	want(VideoFaulted)
	if p.Available() || p.Retry() != nil || p.Retry() == nil {
		t.Fatal("retry must be accepted exactly once")
	}
	want(VideoRecovering)
	want(VideoReady)
	cancel()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("native did not stop")
	}
}
