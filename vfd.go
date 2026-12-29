package kvm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/134ARG/xkvm/internal/supervisor"
	"github.com/134ARG/xkvm/internal/vfd"
)

type VFDConfig struct {
	Enabled    bool   `json:"enabled"`
	DevicePath string `json:"device_path"`
	Theme      string `json:"theme"`
	Brightness int    `json:"brightness"`
}

var vfdState = struct {
	childMu    sync.Mutex
	childStdin io.WriteCloser
}{}

const (
	vfdChildReadyMessage = "READY"
	vfdChildReadyTimeout = 10 * time.Second
	vfdChildRestartDelay = 2 * time.Second
	vfdChildMaxBackoff   = 30 * time.Second
)

func initVFD(ctx context.Context) func() {
	var workers sync.WaitGroup
	cfg := currentConfig().VFD
	if !cfg.Enabled {
		return workers.Wait
	}
	binaryPath, err := os.Executable()
	if err != nil {
		logger.Error().Err(err).Msg("failed to resolve VFD renderer binary")
		return workers.Wait
	}
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-metricsChanged:
				syncVFDChildMetrics()
			}
		}
	}()
	go func() {
		defer workers.Done()
		superviseVFDChild(ctx, binaryPath, cfg.DevicePath)
	}()
	logger.Info().Msg("VFD renderer supervisor started")
	return workers.Wait
}

func superviseVFDChild(ctx context.Context, binaryPath, devicePath string) {
	backoff := vfdChildRestartDelay
	for ctx.Err() == nil {
		ready, err := runVFDChild(ctx, binaryPath, devicePath)
		if ready {
			backoff = vfdChildRestartDelay
		}
		if !supervisor.WaitForRetry(ctx, backoff) {
			return
		}
		logger.Warn().Err(err).Bool("ready", ready).Dur("delay", backoff).Msg("VFD renderer exited; restarting")
		if !ready {
			backoff = min(2*backoff, vfdChildMaxBackoff)
		}
	}
}

// A closed stdin lets the renderer shut down the display. WaitDelay bounds
// shutdown if it is stuck in a hardware call instead of reading commands.
func runVFDChild(ctx context.Context, binaryPath, devicePath string) (bool, error) {
	brightness := currentConfig().VFD.Brightness
	cmd := supervisor.ChildCommand(ctx, binaryPath, "-subcomponent=vfd", "-vfd-device", devicePath,
		"-vfd-brightness", strconv.Itoa(brightness))
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return false, err
	}
	cmd.Cancel = stdin.Close
	if err := cmd.Start(); err != nil {
		return false, err
	}

	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		readySeen := false
		for scanner.Scan() {
			line := scanner.Text()
			if !readySeen && line == vfdChildReadyMessage {
				readySeen = true
				ready <- true
				continue
			}
			fmt.Fprintln(os.Stdout, line)
		}
		if !readySeen {
			ready <- false
		}
	}()

	select {
	case ok := <-ready:
		if !ok {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return false, fmt.Errorf("VFD renderer exited before ready")
		}
	case <-ctx.Done():
		return false, cmd.Wait()
	case <-time.After(vfdChildReadyTimeout):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return false, fmt.Errorf("VFD renderer ready timeout after %v", vfdChildReadyTimeout)
	}

	vfdState.childMu.Lock()
	vfdState.childStdin = stdin
	vfdState.childMu.Unlock()
	defer func() {
		vfdState.childMu.Lock()
		vfdState.childStdin = nil
		vfdState.childMu.Unlock()
	}()
	syncVFDChildConfig()
	syncVFDChildMetrics()
	logger.Info().Int("pid", cmd.Process.Pid).Msg("VFD renderer started")
	return true, cmd.Wait()
}

func syncVFDChildMetrics() {
	vfdState.childMu.Lock()
	defer vfdState.childMu.Unlock()
	if vfdState.childStdin == nil {
		return
	}

	writeVFDChildMessageLocked(currentHostMetrics())
}

func syncVFDChildConfig() {
	vfdState.childMu.Lock()
	defer vfdState.childMu.Unlock()
	if vfdState.childStdin == nil {
		return
	}
	config := currentConfig()
	theme := config.VFD.Theme
	brightness := config.VFD.Brightness
	writeVFDChildMessageLocked(struct {
		Type       string `json:"type"`
		Theme      string `json:"theme"`
		Brightness int    `json:"brightness"`
	}{Type: "config", Theme: theme, Brightness: brightness})
}

// Caller holds childMu so control messages and telemetry cannot interleave.
func writeVFDChildMessageLocked(message any) {
	if vfdState.childStdin == nil {
		return
	}
	payload, err := json.Marshal(message)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to marshal VFD renderer message")
		return
	}
	payload = append(payload, '\n')

	// On error, just log: the supervisor owns the child lifecycle and will
	// observe the exit and restart it. Tearing the pipe down here would turn a
	// transient write hiccup into a forced restart (or, before supervision, a
	// permanently dark display).
	if _, err := vfdState.childStdin.Write(payload); err != nil {
		logger.Debug().Err(err).Msg("failed to write VFD renderer message")
	}
}

func rpcGetVFDConfig() VFDConfig { return currentConfig().VFD }

func rpcSetVFDConfig(settings VFDConfig) error {
	if !vfd.ValidBrightness(settings.Brightness) {
		return fmt.Errorf("invalid VFD brightness: %d", settings.Brightness)
	}
	switch settings.Theme {
	case "numeric", "smart_trends", "smart_numeric", "dense", "triple_bar", "cpu", "mika":
	default:
		return fmt.Errorf("invalid VFD theme: %q", settings.Theme)
	}
	if err := updateConfig(func(c *Config) error { c.VFD = settings; return nil }); err != nil {
		return err
	}
	syncVFDChildConfig()
	return nil
}
