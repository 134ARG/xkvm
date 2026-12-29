package kvm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	hostMetricsTCP         = "tcp"
	hostMetricsUSB         = "usb"
	hostMetricsReadTimeout = 5 * time.Second
)

type HostMetricsConfig struct {
	Enabled    bool   `json:"enabled"`
	Transport  string `json:"transport"`
	ListenPort int    `json:"listen_port"`
}

func (cfg HostMetricsConfig) Validate() error {
	if cfg.Transport != hostMetricsUSB && cfg.Transport != hostMetricsTCP {
		return fmt.Errorf("invalid host metrics transport: %q", cfg.Transport)
	}
	if cfg.ListenPort < 1 || cfg.ListenPort > 65535 {
		return fmt.Errorf("invalid host metrics listen port: %d", cfg.ListenPort)
	}
	return nil
}

// Either display can require the receiver independently of the user's setting.
func (c *Config) needsHostMetrics() bool {
	return c.HostMetrics.Enabled || c.VFD.Enabled || c.VU.Enabled
}

func rpcGetHostMetricsConfig() HostMetricsConfig { return currentConfig().HostMetrics }

func rpcSetHostMetricsConfig(settings HostMetricsConfig) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	return updateConfig(func(c *Config) error { c.HostMetrics = settings; return nil })
}

type HostMetrics struct {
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

// USB is the primary source while fresh. Keep a separate TCP sample so
// unplugging USB, or a late close of an older connection, cannot erase it.
type metricInputs struct {
	usb, tcp HostMetrics
	owner    net.Conn
}

func (m *metricInputs) current(now int64) HostMetrics {
	for _, sample := range []HostMetrics{m.usb, m.tcp} {
		age := now - sample.UpdatedAt
		if sample.Connected && age >= 0 && age < hostMetricsReadTimeout.Milliseconds() {
			return sample
		}
	}
	return HostMetrics{}
}

func (m *metricInputs) update(conn net.Conn, sample HostMetrics) {
	if conn == nil {
		sample.Transport = hostMetricsUSB
		m.usb = sample
	} else if sample.Connected {
		sample.Transport = hostMetricsTCP
		m.tcp = sample
		m.owner = conn
	} else if m.owner == conn {
		m.tcp = HostMetrics{}
		m.owner = nil
	}
}

var hostInputs struct {
	sync.Mutex
	metricInputs
	expiry *time.Timer
}

// Never block the USB IO loop on a slow VFD child pipe. The VFD only
// needs the latest snapshot, not every intermediate update.
var metricsChanged = make(chan struct{}, 1)

func notifyMetricsChanged() {
	select {
	case metricsChanged <- struct{}{}:
	default:
	}
}

func publishMetrics(conn net.Conn, sample HostMetrics) {
	hostInputs.Lock()
	hostInputs.update(conn, sample)
	if conn == nil {
		if hostInputs.expiry != nil {
			hostInputs.expiry.Stop()
		}
		if sample.Connected {
			// A stopped host process does not disconnect the USB cable.
			hostInputs.expiry = time.AfterFunc(hostMetricsReadTimeout, notifyMetricsChanged)
		}
	}
	hostInputs.Unlock()
	notifyMetricsChanged()
}

func currentHostMetrics() HostMetrics {
	hostInputs.Lock()
	defer hostInputs.Unlock()
	return hostInputs.current(time.Now().UnixMilli())
}

func decodeMetrics(line []byte) (hostMetricsPayload, error) {
	var payload hostMetricsPayload
	if err := json.Unmarshal(line, &payload); err != nil {
		return payload, err
	}
	if payload.Metrics == nil {
		return payload, errors.New("missing metrics object")
	}
	return payload, nil
}

func receiveUSBMetrics(line []byte) uint64 {
	if line == nil {
		publishMetrics(nil, HostMetrics{})
		return 0
	}
	payload, err := decodeMetrics(line)
	if err != nil {
		return 0
	}
	publishMetrics(nil, hostMetricsFromPayload(payload, true))
	return payload.Seq
}

func initHostMetricsListener() {
	config := currentConfig()
	if !config.needsHostMetrics() {
		return
	}
	port := config.HostMetrics.ListenPort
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
	go runHostMetricsServer(listener)
	logger.Info().Str("address", listener.Addr().String()).Msg("host metrics server started")
}

func runHostMetricsServer(listener net.Listener) {
	defer listener.Close()

	for {
		conn, err := listener.Accept()
		if err != nil {
			logger.Warn().Err(err).Msg("host metrics accept failed")
			time.Sleep(time.Second)
			continue
		}
		go handleHostMetricsConn(conn)
	}
}

func handleHostMetricsConn(conn net.Conn) {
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

	publishMetrics(conn, HostMetrics{})
	logger.Info().Str("remote", conn.RemoteAddr().String()).Msg("host metrics disconnected")
}

func hostMetricsFromPayload(payload hostMetricsPayload, connected bool) HostMetrics {
	return HostMetrics{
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

func ptr[T any](value T) *T {
	return &value
}
