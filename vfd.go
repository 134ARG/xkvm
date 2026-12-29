package kvm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/134ARG/xkvm/internal/vfd"
)

type VFDConfig struct {
	Enabled               bool   `json:"enabled"`
	HostMetricsEnabled    bool   `json:"hostMetricsEnabled"`
	HostMetricsTransport  string `json:"hostMetricsTransport"`
	DevicePath            string `json:"devicePath"`
	Theme                 string `json:"theme"`
	Brightness            *int   `json:"brightness,omitempty"`
	HostMetricsListenPort int    `json:"hostMetricsListenPort"`
}

type VFDHostMetrics struct {
	Transport   string   `json:"transport,omitempty"`
	CPUUtil     *float64 `json:"cpuUtil"`
	RAMUtil     *float64 `json:"ramUtil"`
	GPUUtil     *float64 `json:"gpuUtil"`
	CPUTemp     *float64 `json:"cpuTemp"`
	GPUTemp     *float64 `json:"gpuTemp"`
	NetRxBytes  *float64 `json:"netRxBytes"`
	NetTxBytes  *float64 `json:"netTxBytes"`
	UptimeSec   *int     `json:"uptimeSec"`
	FailedUnits *int     `json:"failedUnits"`
	Connected   bool     `json:"connected"`
	UpdatedAt   int64    `json:"updatedAt"`
}

type hostMetricsPayload struct {
	Seq     uint64 `json:"seq,omitempty"`
	Metrics *struct {
		CPU struct {
			Util float64 `json:"util"`
		} `json:"cpu"`
		RAM struct {
			Util float64 `json:"util"`
		} `json:"ram"`
		GPU struct {
			Util float64  `json:"util"`
			Temp *float64 `json:"temp"`
		} `json:"gpu"`
		Temp struct {
			CPU *float64 `json:"cpu"`
			GPU *float64 `json:"gpu"`
		} `json:"temp"`
		Net struct {
			RxBytes float64 `json:"rx_bytes"`
			TxBytes float64 `json:"tx_bytes"`
		} `json:"net"`
		Sys struct {
			Uptime      int `json:"uptime"`
			FailedUnits int `json:"failed_units"`
		} `json:"sys"`
	} `json:"metrics"`
}

var vfdState = struct {
	childMu    sync.Mutex
	childStdin io.WriteCloser
}{}

const (
	vfdChildReadyMessage   = "READY"
	vfdChildReadyTimeout   = 10 * time.Second
	vfdChildRestartDelay   = 2 * time.Second
	vfdChildMaxBackoff     = 30 * time.Second
	hostMetricsReadTimeout = 5 * time.Second
)

func initHostMetricsListener() {
	go func() {
		for range metricsChanged {
			syncVFDChildMetrics()
		}
	}()
	config := currentConfig()
	enabled := config.HostMetricsEnabled || config.VFDEnabled || config.VU.Enabled
	port := config.HostMetricsListenPort
	if !enabled {
		return
	}
	if err := startHostMetricsListener(port); err != nil {
		logger.Warn().Err(err).Msg("failed to start host metrics listener")
	}
}

var hostMetricsListener struct {
	sync.Mutex
	listener net.Listener
}

// VU can be enabled live. Reuse the existing listener if already running;
// changing its port still requires a restart, as in the existing settings.
func startHostMetricsListener(port int) error {
	hostMetricsListener.Lock()
	defer hostMetricsListener.Unlock()
	if hostMetricsListener.listener != nil {
		return nil
	}
	listener, err := listenHostMetrics(port)
	if err != nil {
		return err
	}
	serveHostMetrics(listener)
	return nil
}

func listenHostMetrics(port int) (net.Listener, error) {
	if port <= 0 {
		port = 9101
	}
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf("listen for host metrics on %d: %w", port, err)
	}
	return listener, nil
}

// Called with hostMetricsListener locked.
func serveHostMetrics(listener net.Listener) {
	hostMetricsListener.listener = listener
	go runVFDHostMetricsServer(listener)
	logger.Info().Str("address", listener.Addr().String()).Msg("host metrics server started")
}

func initVFD() {
	config := currentConfig()
	if !config.VFDEnabled {
		return
	}

	go superviseVFDChild(config.VFDDevicePath)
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
	brightness := config.VFDBrightness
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

func runVFDHostMetricsServer(listener net.Listener) {
	defer listener.Close()

	for {
		conn, err := listener.Accept()
		if err != nil {
			logger.Warn().Err(err).Msg("host metrics accept failed")
			time.Sleep(time.Second)
			continue
		}
		go handleVFDHostMetricsConn(conn)
	}
}

func handleVFDHostMetricsConn(conn net.Conn) {
	defer conn.Close()
	logger.Info().Str("remote", conn.RemoteAddr().String()).Msg("host metrics connected")

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), 1024*1024)
	_ = conn.SetReadDeadline(time.Now().Add(hostMetricsReadTimeout))
	for scanner.Scan() {
		payload, err := decodeMetrics(scanner.Bytes())
		if err != nil {
			logger.Debug().Err(err).Msg("invalid host metrics payload")
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(hostMetricsReadTimeout))
		publishMetrics(conn, hostMetricsFromPayload(payload, true))
	}
	if err := scanner.Err(); err != nil {
		logger.Debug().Err(err).Str("remote", conn.RemoteAddr().String()).Msg("host metrics read ended")
	}

	publishMetrics(conn, VFDHostMetrics{})
	logger.Info().Str("remote", conn.RemoteAddr().String()).Msg("host metrics disconnected")
}

func hostMetricsFromPayload(payload hostMetricsPayload, connected bool) VFDHostMetrics {
	return VFDHostMetrics{
		CPUUtil:     ptr(payload.Metrics.CPU.Util),
		RAMUtil:     ptr(payload.Metrics.RAM.Util),
		GPUUtil:     ptr(payload.Metrics.GPU.Util),
		CPUTemp:     payload.Metrics.Temp.CPU,
		GPUTemp:     gpuTempFromPayload(payload),
		NetRxBytes:  ptr(payload.Metrics.Net.RxBytes),
		NetTxBytes:  ptr(payload.Metrics.Net.TxBytes),
		UptimeSec:   ptr(payload.Metrics.Sys.Uptime),
		FailedUnits: ptr(payload.Metrics.Sys.FailedUnits),
		Connected:   connected,
		UpdatedAt:   time.Now().UnixMilli(),
	}
}

func gpuTempFromPayload(payload hostMetricsPayload) *float64 {
	if payload.Metrics.Temp.GPU != nil {
		return payload.Metrics.Temp.GPU
	}
	return payload.Metrics.GPU.Temp
}

func syncVFDChildMetrics() {
	vfdState.childMu.Lock()
	defer vfdState.childMu.Unlock()
	if vfdState.childStdin == nil {
		return
	}

	metrics, _ := rpcGetVFDHostMetrics()
	writeVFDChildMessageLocked(metrics)
}

func syncVFDChildConfig() {
	vfdState.childMu.Lock()
	defer vfdState.childMu.Unlock()
	if vfdState.childStdin == nil {
		return
	}
	config := currentConfig()
	theme := config.VFDTheme
	brightness := config.VFDBrightness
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

func ptr[T any](value T) *T {
	return &value
}

func rpcGetVFDConfig() (VFDConfig, error) {
	config := currentConfig()
	return VFDConfig{
		Enabled:               config.VFDEnabled,
		HostMetricsEnabled:    config.HostMetricsEnabled || config.VFDEnabled || config.VU.Enabled,
		DevicePath:            config.VFDDevicePath,
		Theme:                 config.VFDTheme,
		Brightness:            ptr(config.VFDBrightness),
		HostMetricsListenPort: config.HostMetricsListenPort,
		HostMetricsTransport:  config.HostMetricsTransport,
	}, nil
}

func rpcSetVFDConfig(vfdConfig VFDConfig) error {
	if vfdConfig.Brightness != nil && !vfd.ValidBrightness(*vfdConfig.Brightness) {
		return fmt.Errorf("invalid VFD brightness: %d", *vfdConfig.Brightness)
	}
	switch vfdConfig.HostMetricsTransport {
	case "", hostMetricsUSB, hostMetricsTCP:
	default:
		return fmt.Errorf("invalid host metrics transport: %q", vfdConfig.HostMetricsTransport)
	}
	if vfdConfig.HostMetricsListenPort <= 0 || vfdConfig.HostMetricsListenPort > 65535 {
		return fmt.Errorf("invalid host metrics listen port: %d", vfdConfig.HostMetricsListenPort)
	}
	if vfdConfig.Theme != "" {
		switch vfdConfig.Theme {
		case "numeric", "smart_trends", "smart_numeric", "dense", "triple_bar", "cpu", "mika":
		default:
			return fmt.Errorf("invalid VFD theme: %q", vfdConfig.Theme)
		}
	}

	if err := updateConfig(func(config *Config) error {
		config.VFDEnabled = vfdConfig.Enabled
		config.HostMetricsEnabled = vfdConfig.HostMetricsEnabled
		if config.VFDEnabled || config.VU.Enabled {
			config.HostMetricsEnabled = true
		}
		config.VFDDevicePath = vfdConfig.DevicePath
		if vfdConfig.Brightness != nil {
			config.VFDBrightness = *vfdConfig.Brightness
		}
		if vfdConfig.Theme != "" {
			config.VFDTheme = vfdConfig.Theme
		}
		config.HostMetricsListenPort = vfdConfig.HostMetricsListenPort
		// Older clients save VFD settings without a transport field.
		if vfdConfig.HostMetricsTransport != "" {
			config.HostMetricsTransport = vfdConfig.HostMetricsTransport
		}
		return nil
	}); err != nil {
		return err
	}
	syncVFDChildConfig()
	return nil
}
