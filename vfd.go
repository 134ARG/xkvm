package kvm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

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

func initVFD() {
	config := currentConfig()
	if !config.VFD.Enabled {
		return
	}

	go func() {
		for range metricsChanged {
			syncVFDChildMetrics()
		}
	}()
	go superviseVFDChild(config.VFD.DevicePath)
	logger.Info().Msg("VFD renderer supervisor started")
}

// superviseVFDChild keeps the VFD renderer subprocess alive: it (re)starts the
// child whenever it exits or fails to start, so a transient renderer crash or a
// broken stdin pipe no longer leaves the display permanently dark. Start
// failures back off exponentially; a child that ran successfully resets the
// backoff before being restarted.
func superviseVFDChild(devicePath string) {
	backoff := vfdChildRestartDelay
	for {
		waitExit, ok := startVFDChildAttempt(devicePath)
		if ok {
			backoff = vfdChildRestartDelay
			waitExit() // blocks until the child exits
			logger.Warn().Dur("restart_delay", vfdChildRestartDelay).Msg("VFD renderer exited; restarting")
			time.Sleep(vfdChildRestartDelay)
			continue
		}

		logger.Warn().Dur("backoff", backoff).Msg("VFD renderer failed to start; retrying")
		time.Sleep(backoff)
		backoff *= 2
		if backoff > vfdChildMaxBackoff {
			backoff = vfdChildMaxBackoff
		}
	}
}

// startVFDChildAttempt starts the renderer subprocess and waits for its READY
// handshake. On success it returns a waitExit function that blocks until the
// child exits (cleaning up the stdin handle) and ok=true; on any failure it
// returns nil, false.
func startVFDChildAttempt(devicePath string) (func(), bool) {
	binaryPath, err := os.Executable()
	if err != nil {
		logger.Warn().Err(err).Msg("failed to resolve executable for VFD renderer process")
		return nil, false
	}

	config := currentConfig()
	brightness := config.VFD.Brightness
	cmd := exec.Command(binaryPath, "-subcomponent=vfd", "-vfd-device", devicePath,
		"-vfd-brightness", strconv.Itoa(brightness))
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGTERM,
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logger.Warn().Err(err).Msg("failed to open VFD renderer stdout")
		return nil, false
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		logger.Warn().Err(err).Msg("failed to open VFD renderer stdin")
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		logger.Warn().Err(err).Msg("failed to start VFD renderer process")
		return nil, false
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
			_ = stdin.Close()
			_ = cmd.Wait()
			logger.Warn().Msg("VFD renderer exited before ready")
			return nil, false
		}
	case <-time.After(vfdChildReadyTimeout):
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		logger.Warn().Dur("timeout", vfdChildReadyTimeout).Msg("VFD renderer ready timeout")
		return nil, false
	}

	vfdState.childMu.Lock()
	vfdState.childStdin = stdin
	vfdState.childMu.Unlock()
	syncVFDChildConfig()
	syncVFDChildMetrics()

	logger.Info().Int("pid", cmd.Process.Pid).Msg("VFD renderer started")

	waitExit := func() {
		waitErr := cmd.Wait()
		vfdState.childMu.Lock()
		if vfdState.childStdin == stdin {
			vfdState.childStdin = nil
		}
		vfdState.childMu.Unlock()
		_ = stdin.Close()
		if waitErr != nil {
			logger.Warn().Err(waitErr).Msg("VFD renderer exited")
		} else {
			logger.Info().Msg("VFD renderer exited")
		}
	}
	return waitExit, true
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
