package native

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// The proxy launches its own executable. Stand in for the hardware helper
// with only the real readiness handshake and Unix gRPC service.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "-subcomponent=native" && os.Getenv("XKVM_TEST_NATIVE_DIR") != "" {
		runTestNative()
		return
	}
	os.Exit(m.Run())
}

func runTestNative() {
	dir := os.Getenv("XKVM_TEST_NATIVE_DIR")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	logger := zerolog.Nop()
	srv, lis, err := StartGRPCServer(NewGRPCServer(&Native{}, &logger), "@"+os.Getenv("XKVM_NATIVE_CTRL_UNIX_SOCKET"), &logger)
	if err != nil {
		panic(err)
	}
	defer srv.Stop()
	defer lis.Close()
	fmt.Fprintln(os.Stdout, os.Getenv("XKVM_NATIVE_HANDSHAKE_MESSAGE"))
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
			if os.Remove(filepath.Join(dir, "exit")) == nil {
				os.Exit(23)
			}
		}
	}
}

func TestNativeRestartThenShutdown(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XKVM_TEST_NATIVE_DIR", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	restarted := make(chan struct{}, 1)
	p, err := NewNativeProxy(NativeOptions{OnNativeRestart: func() { restarted <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	var phases []string
	p.logDiagnostics = func(phase string) { phases = append(phases, phase) }
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exit"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-restarted:
	case <-ctx.Done():
		t.Fatal("native did not recover")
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
