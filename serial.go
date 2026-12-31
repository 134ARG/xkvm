package kvm

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/pion/webrtc/v4"
	"go.bug.st/serial"
)

// All changes of channel, port and mode are serialized. A delayed close
// from another channel must never release the current channel's port.
var (
	portLock  sync.Mutex
	port      serial.Port
	portOwner *webrtc.DataChannel
)

func closeSerialPort(owner *webrtc.DataChannel) {
	portLock.Lock()
	defer portLock.Unlock()
	if port != nil && (owner == nil || portOwner == owner) {
		_ = port.Close()
		port, portOwner = nil, nil
	}
}

var serialPortMode = &serial.Mode{
	BaudRate: 115200,
	DataBits: 8,
	Parity:   serial.NoParity,
	StopBits: serial.OneStopBit,
}

// HardwarePort represents a discovered serial port or GPIO chip.
type HardwarePort struct {
	Path string `json:"path"`
	Type string `json:"type"` // "serial" or "gpio"
	Info string `json:"info"` // human-readable label
}

// discoverSerialPorts returns all serial ports found on the system using
// go.bug.st/serial's built-in enumeration.
func discoverSerialPorts() []HardwarePort {
	ports, err := serial.GetPortsList()
	if err != nil {
		serialLogger.Warn().Err(err).Msg("failed to enumerate serial ports")
		return nil
	}
	var result []HardwarePort
	for _, p := range ports {
		result = append(result, HardwarePort{
			Path: p,
			Type: "serial",
			Info: classifySerialPort(p),
		})
	}
	return result
}

// classifySerialPort returns a human-readable label based on the port path.
func classifySerialPort(path string) string {
	switch {
	case strings.HasPrefix(path, "/dev/ttyUSB"):
		return "USB Serial Adapter"
	case strings.HasPrefix(path, "/dev/ttyACM"):
		return "USB CDC ACM"
	case strings.HasPrefix(path, "/dev/ttyAMA"):
		return "ARM UART"
	case strings.HasPrefix(path, "/dev/ttyS"):
		return "Hardware UART"
	default:
		return "Serial Port"
	}
}

func (s *Session) handleSerialChannel(d *webrtc.DataChannel) {
	d.OnClose(func() { closeSerialPort(d) })
	d.OnMessage(func(msg webrtc.DataChannelMessage) {
		// Do not let a close/reopen recycle the descriptor during a write.
		portLock.Lock()
		defer portLock.Unlock()
		if portOwner == d && s == getCurrentSession() {
			if _, err := port.Write(msg.Data); err != nil {
				serialLogger.Warn().Err(err).Msg("Serial write failed")
			}
		}
	})
	d.OnOpen(func() {
		if !s.waitActive() {
			_ = d.Close()
			return
		}
		p, err := s.openSerialPort(d)
		if err != nil {
			serialLogger.Warn().Err(err).Msg("Opening serial console")
			_ = d.Close()
			return
		}
		defer closeSerialPort(d)
		defer d.Close()
		buf := make([]byte, 1024)
		for {
			n, err := p.Read(buf)
			if err != nil || (n > 0 && d.Send(buf[:n]) != nil) {
				return
			}
		}
	})
}

func (s *Session) openSerialPort(d *webrtc.DataChannel) (serial.Port, error) {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	portLock.Lock()
	defer portLock.Unlock()
	path := currentConfig().Serial.PortPath
	if s != getCurrentSession() || d.ReadyState() != webrtc.DataChannelStateOpen || path == "" {
		return nil, fmt.Errorf("serial console unavailable")
	}
	if port != nil {
		_ = port.Close()
		port, portOwner = nil, nil
	}
	p, err := serial.Open(path, serialPortMode)
	if err != nil {
		return nil, err
	}
	port, portOwner = p, d
	return p, nil
}

func rpcGetSerialPortPath() string { return currentConfig().Serial.PortPath }

func rpcSetSerialPortPath(path string) error {
	if err := updateConfig(func(c *Config) error {
		c.Serial.PortPath = path
		return nil
	}); err != nil {
		return err
	}
	closeSerialPort(nil)
	return nil
}

type SerialSettings struct {
	BaudRate string `json:"baudRate"`
	DataBits string `json:"dataBits"`
	StopBits string `json:"stopBits"`
	Parity   string `json:"parity"`
}

func rpcGetSerialSettings() (SerialSettings, error) {
	portLock.Lock()
	defer portLock.Unlock()
	settings := SerialSettings{
		BaudRate: strconv.Itoa(serialPortMode.BaudRate),
		DataBits: strconv.Itoa(serialPortMode.DataBits),
		StopBits: "1",
		Parity:   "none",
	}

	switch serialPortMode.StopBits {
	case serial.OneStopBit:
		settings.StopBits = "1"
	case serial.OnePointFiveStopBits:
		settings.StopBits = "1.5"
	case serial.TwoStopBits:
		settings.StopBits = "2"
	}

	switch serialPortMode.Parity {
	case serial.NoParity:
		settings.Parity = "none"
	case serial.OddParity:
		settings.Parity = "odd"
	case serial.EvenParity:
		settings.Parity = "even"
	case serial.MarkParity:
		settings.Parity = "mark"
	case serial.SpaceParity:
		settings.Parity = "space"
	}

	return settings, nil
}

func rpcSetSerialSettings(settings SerialSettings) error {
	baudRate, err := strconv.Atoi(settings.BaudRate)
	if err != nil {
		return fmt.Errorf("invalid baud rate: %v", err)
	}
	dataBits, err := strconv.Atoi(settings.DataBits)
	if err != nil {
		return fmt.Errorf("invalid data bits: %v", err)
	}

	var stopBits serial.StopBits
	switch settings.StopBits {
	case "1":
		stopBits = serial.OneStopBit
	case "1.5":
		stopBits = serial.OnePointFiveStopBits
	case "2":
		stopBits = serial.TwoStopBits
	default:
		return fmt.Errorf("invalid stop bits: %s", settings.StopBits)
	}

	var parity serial.Parity
	switch settings.Parity {
	case "none":
		parity = serial.NoParity
	case "odd":
		parity = serial.OddParity
	case "even":
		parity = serial.EvenParity
	case "mark":
		parity = serial.MarkParity
	case "space":
		parity = serial.SpaceParity
	default:
		return fmt.Errorf("invalid parity: %s", settings.Parity)
	}
	portLock.Lock()
	defer portLock.Unlock()
	serialPortMode = &serial.Mode{
		BaudRate: baudRate,
		DataBits: dataBits,
		StopBits: stopBits,
		Parity:   parity,
	}

	if port != nil {
		return port.SetMode(serialPortMode)
	}

	return nil
}
