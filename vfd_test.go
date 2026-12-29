package kvm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVFDSupervisorShutdown(t *testing.T) {
	for _, phase := range []string{"starting", "running", "backoff"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			useTestConfig(t, dir)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			binary := filepath.Join(dir, "renderer")
			t.Setenv("XKVM_TEST_RENDERER_DIR", dir)
			t.Setenv("XKVM_TEST_PHASE", phase)
			script := `#!/bin/sh
cd "$XKVM_TEST_RENDERER_DIR" || exit 1
echo started >> attempts
case "$XKVM_TEST_PHASE" in
  running) echo READY; read -r config; read -r metrics ;;
  backoff) touch checkpoint; exit 1 ;;
esac
touch checkpoint
while read -r line; do :; done
touch stopped
`
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { defer close(done); superviseVFDChild(ctx, binary, "") }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(dir, "checkpoint")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("renderer did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("shutdown waited for handshake or backoff")
			}
			if data, err := os.ReadFile(filepath.Join(dir, "attempts")); err != nil || string(data) != "started\n" {
				t.Fatalf("unexpected restart: %q, %v", data, err)
			}
			if phase != "backoff" {
				if _, err := os.Stat(filepath.Join(dir, "stopped")); err != nil {
					t.Fatal("renderer did not receive EOF", err)
				}
			}
			if vfdState.childStdin != nil {
				t.Fatal("stale renderer pipe")
			}
		})
	}
}
