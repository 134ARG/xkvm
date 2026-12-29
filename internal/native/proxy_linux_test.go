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
	if err := os.WriteFile(filepath.Join(dir, "started"), []byte("ready"), 0600); err != nil {
		panic(err)
	}
	if os.Getenv("XKVM_TEST_NO_HANDSHAKE") == "" {
		fmt.Fprintln(os.Stdout, os.Getenv("XKVM_NATIVE_HANDSHAKE_MESSAGE"))
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
			if os.Remove(filepath.Join(dir, "exit")) == nil {
				os.Exit(23)
			}
		}
	}
}

func TestNativeMonitor(t *testing.T) {
	for _, name := range []string{"shutdown", "child_exits_first", "restart_then_shutdown"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XKVM_TEST_NATIVE_DIR", dir)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			restarted := make(chan struct{}, 1)
			p, err := NewNativeProxy(NativeOptions{OnNativeRestart: func() { restarted <- struct{}{} }})
			if err != nil {
				t.Fatal(err)
			}
			var phases []string
			p.logDiagnostics = func(phase string) { phases = append(phases, phase) }
			if err := p.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if name != "shutdown" {
				if err := os.WriteFile(filepath.Join(dir, "exit"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch name {
			case "child_exits_first":
				// Older systemd units can signal the child before the app.
				// Cancel once the monitor has observed the exit.
				for {
					p.clientMu.RLock()
					disconnected := p.client == nil
					p.clientMu.RUnlock()
					if disconnected {
						break
					}
					select {
					case <-ctx.Done():
						t.Fatal("native did not exit")
					case <-time.After(10 * time.Millisecond):
					}
				}
			case "restart_then_shutdown":
				select {
				case <-restarted:
				case <-ctx.Done():
					t.Fatal("native did not restart")
				}
			}
			cancel()
			select {
			case <-p.done:
			case <-time.After(5 * time.Second):
				t.Fatal("native did not stop")
			}
			if name == "restart_then_shutdown" {
				if p.restarts != 1 || len(phases) != 1 || phases[0] != "crash" {
					t.Fatalf("restarts=%d diagnostics=%v", p.restarts, phases)
				}
			} else if p.restarts != 0 || len(phases) != 0 {
				t.Fatalf("shutdown triggered restart or diagnostic: %v", phases)
			}
			if p.client != nil {
				t.Fatal("client not released")
			}
		})
	}
}

func TestNativeCancelDuringHandshake(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XKVM_TEST_NATIVE_DIR", dir)
	t.Setenv("XKVM_TEST_NO_HANDSHAKE", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := NewNativeProxy(NativeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p.logDiagnostics = func(phase string) { t.Errorf("unexpected diagnostics: %s", phase) }
	result := make(chan error, 1)
	go func() { result <- p.Start(ctx) }()
	timeout := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("start failed before cancel: %v", err)
		case <-timeout:
			t.Fatal("helper did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expected start to be canceled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stuck waiting for handshake")
	}
}
