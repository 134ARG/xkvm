package kvm

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/warthog618/go-gpiocdev"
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

var (
	// ATX LED state is written by the single runATXControl poller and read from
	// RPC/event goroutines; atomics keep those reads/writes race-free.
	ledHDDState       atomic.Bool
	ledPWRState       atomic.Bool
	atxStateAvailable atomic.Bool
	// btnRSTState bool
	// btnPWRState bool
	atxStopChan chan struct{}
)

func mountATXControl() error {
	if atxStopChan != nil {
		return nil
	}
	serialLogger.Info().Msg("ATX control mounting")
	atxStopChan = make(chan struct{})
	go runATXControl()
	return nil
}

func runATXControl() {
	scopedLogger := serialLogger.With().Str("service", "atx_control").Logger()
	scopedLogger.Info().Msg("ATX control polling started")

	// Initialize default states
	ledHDDState.Store(false)
	ledPWRState.Store(false)
	atxStateAvailable.Store(false)
	// btnRSTState = false
	// btnPWRState = false

	prevPWR := false
	prevHDD := false
	prevAvailable := false

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-atxStopChan:
			scopedLogger.Info().Msg("ATX control polling stopped")
			return
		case <-ticker.C:
			config := currentConfig()
			pwrValue, pwrAvailable := readGPIOInput(config.GPIO.PowerLED.Chip, config.GPIO.PowerLED.Line)
			hddValue, hddAvailable := readGPIOInput(config.GPIO.HDDLED.Chip, config.GPIO.HDDLED.Line)

			pwr := pwrAvailable && pwrValue == config.GPIO.PowerLED.ActiveHigh
			hdd := hddAvailable && hddValue == config.GPIO.HDDLED.ActiveHigh
			hdd = pwr && hdd

			events.Power(pwrAvailable, pwr)
			atxStateAvailable.Store(pwrAvailable)
			ledPWRState.Store(pwr)
			ledHDDState.Store(hdd)

			if pwr != prevPWR || hdd != prevHDD || pwrAvailable != prevAvailable {
				prevPWR = pwr
				prevHDD = hdd
				prevAvailable = pwrAvailable
				triggerATXStateUpdate()
			}
		}
	}
}

func triggerATXStateUpdate() {
	go func() {
		cs := getCurrentSession()
		if cs == nil {
			return
		}
		writeJSONRPCEvent("atxState", currentATXState(), cs)
	}()
}

func pressATXPowerButton(duration time.Duration) error {
	config := currentConfig()
	return pulseGPIO(config.GPIO.Power.Chip, config.GPIO.Power.Line, duration, config.GPIO.Power.ActiveHigh)
}

func pressATXResetButton(duration time.Duration) error {
	config := currentConfig()
	return pulseGPIO(config.GPIO.Reset.Chip, config.GPIO.Reset.Line, duration, config.GPIO.Reset.ActiveHigh)
}

func currentATXState() ATXState {
	return ATXState{
		Power:             ledPWRState.Load(),
		HDD:               ledHDDState.Load(),
		ATXStateAvailable: atxStateAvailable.Load(),
	}
}

// readGPIOInput reads a single GPIO line as input.
// The second return value is false when the line is unconfigured or unreadable.
func readGPIOInput(chip string, line int) (bool, bool) {
	if chip == "" || line < 0 {
		return false, false
	}

	l, err := gpiocdev.RequestLine(chip, line, gpiocdev.AsInput)
	if err != nil {
		serialLogger.Trace().Err(err).Str("chip", chip).Int("line", line).Msg("failed to request GPIO input line")
		return false, false
	}
	defer l.Close()

	val, err := l.Value()
	if err != nil {
		serialLogger.Trace().Err(err).Str("chip", chip).Int("line", line).Msg("failed to read GPIO input value")
		return false, false
	}
	return val != 0, true
}

// pulseGPIO opens a GPIO line, drives it to idle state, then pulses to active
// state for the given duration. Polarity is determined by activeHigh.
func pulseGPIO(chip string, line int, duration time.Duration, activeHigh bool) error {
	if chip == "" || line < 0 {
		return fmt.Errorf("ATX GPIO is not configured")
	}

	activeVal := 1
	idleVal := 0
	if !activeHigh {
		activeVal = 0
		idleVal = 1
	}

	l, err := gpiocdev.RequestLine(chip, line, gpiocdev.AsOutput(idleVal))
	if err != nil {
		return fmt.Errorf("failed to request GPIO %s line %d: %w", chip, line, err)
	}
	defer l.Close()

	// Clear: drive to idle
	if err := l.SetValue(idleVal); err != nil {
		return fmt.Errorf("failed to set GPIO idle: %w", err)
	}
	time.Sleep(10 * time.Millisecond)

	// Pulse: drive to active for duration
	if err := l.SetValue(activeVal); err != nil {
		return fmt.Errorf("failed to set GPIO active: %w", err)
	}
	time.Sleep(duration)

	// Release: drive to idle
	if err := l.SetValue(idleVal); err != nil {
		return fmt.Errorf("failed to set GPIO idle after pulse: %w", err)
	}

	serialLogger.Info().Str("chip", chip).Int("line", line).Dur("duration", duration).Bool("activeHigh", activeHigh).Msg("GPIO pulse complete")
	return nil
}

var extensionMu sync.Mutex
var dcStopChan chan struct{}
var dcState DCPowerState

func mountDCControl() error {
	serialLogger.Info().Msg("DC control mounting")
	dcStopChan = make(chan struct{})
	dcState = DCPowerState{RestoreState: -1}
	go runDCControl(dcStopChan)
	return nil
}

func unmountDCControl() error {
	serialLogger.Info().Msg("DC control unmounting")
	if dcStopChan != nil {
		close(dcStopChan)
		dcStopChan = nil
	}
	return nil
}

func runDCControl(stop <-chan struct{}) {
	scopedLogger := serialLogger.With().Str("service", "dc_control").Logger()
	scopedLogger.Info().Msg("DC control polling started")

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			scopedLogger.Info().Msg("DC control polling stopped")
			return
		case <-ticker.C:
			// TODO: Read actual DC state from hardware
			// dcState.IsOn = readDCPowerState()
			// dcState.Voltage = readDCVoltage()
			// dcState.Current = readDCCurrent()
			// dcState.Power = dcState.Voltage * dcState.Current
		}
	}
}

func setDCPowerState(on bool) error {
	// DC power control disabled - stub implementation for future custom logic
	serialLogger.Info().Bool("on", on).Msg("DC power state change requested (stub implementation)")
	return nil
}

func setDCRestoreState(state int) error {
	// DC restore state control disabled - stub implementation for future custom logic
	serialLogger.Info().Int("state", state).Msg("DC restore state change requested (stub implementation)")
	return nil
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

// discoverGPIOChips returns all GPIO character devices found on the system.
// Uses chardev ioctl via go-gpiocdev for chip info (works without sysfs).
func discoverGPIOChips() []HardwarePort {
	chips, err := filepath.Glob("/dev/gpiochip*")
	if err != nil {
		serialLogger.Warn().Err(err).Msg("failed to glob GPIO chips")
		return nil
	}
	var result []HardwarePort
	for _, chipPath := range chips {
		name, label, lines := readGPIOChipInfo(chipPath)
		info := name
		if label != "" {
			info = label
		}
		info += fmt.Sprintf(" (%d lines)", lines)
		result = append(result, HardwarePort{
			Path: chipPath,
			Type: "gpio",
			Info: info,
		})
	}
	return result
}

// readGPIOChipInfo reads chip name, label, and line count via chardev ioctl.
func readGPIOChipInfo(chipPath string) (name string, label string, lines int) {
	c, err := gpiocdev.NewChip(chipPath)
	if err != nil {
		serialLogger.Warn().Err(err).Str("chip", chipPath).Msg("failed to open GPIO chip")
		return filepath.Base(chipPath), "", 0
	}
	defer c.Close()
	return c.Name, c.Label, c.Lines()
}

// getGPIOChipLineCount returns the number of lines for a given chip path.
func getGPIOChipLineCount(chipPath string) (int, error) {
	c, err := gpiocdev.NewChip(chipPath)
	if err != nil {
		return 0, fmt.Errorf("failed to open GPIO chip %s: %w", chipPath, err)
	}
	defer c.Close()
	return c.Lines(), nil
}

func initSerialPort() {
	// Serial port ATX/DC control disabled on this platform
	// Custom control logic can be added here in the future
	serialLogger.Info().Msg("Serial port control disabled - using stub implementation")

	_ = mountATXControl()

	extensionMu.Lock()
	defer extensionMu.Unlock()
	switch currentConfig().ActiveExtension {
	case "dc-power":
		_ = mountDCControl()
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

type DCPowerState struct {
	IsOn         bool    `json:"isOn"`
	Voltage      float64 `json:"voltage"`
	Current      float64 `json:"current"`
	Power        float64 `json:"power"`
	RestoreState int     `json:"restoreState"`
}

func rpcGetDCPowerState() (DCPowerState, error) {
	extensionMu.Lock()
	defer extensionMu.Unlock()
	return dcState, nil
}

func rpcSetDCPowerState(enabled bool) error {
	logger.Info().Bool("enabled", enabled).Msg("Setting DC power state")
	err := setDCPowerState(enabled)
	if err != nil {
		return fmt.Errorf("failed to set DC power state: %w", err)
	}
	return nil
}

func rpcSetDCRestoreState(state int) error {
	logger.Info().Int("state", state).Msg("Setting DC restore state")
	err := setDCRestoreState(state)
	if err != nil {
		return fmt.Errorf("failed to set DC restore state: %w", err)
	}
	return nil
}

func rpcGetActiveExtension() (string, error) {
	return currentConfig().ActiveExtension, nil
}

func rpcSetActiveExtension(extensionId string) error {
	switch extensionId {
	case "", "dc-power", "serial-console":
	default:
		return fmt.Errorf("invalid extension: %q", extensionId)
	}
	extensionMu.Lock()
	defer extensionMu.Unlock()
	previous := currentConfig().ActiveExtension
	if previous == extensionId {
		return nil
	}
	if err := updateConfig(func(c *Config) error {
		c.ActiveExtension = extensionId
		return nil
	}); err != nil {
		return err
	}
	if previous == "dc-power" {
		_ = unmountDCControl()
	}
	switch extensionId {
	case "dc-power":
		_ = mountDCControl()
	}
	return nil
}

func rpcSetATXPowerAction(action string) error {
	var press func(time.Duration) error
	duration := 200 * time.Millisecond
	switch action {
	case "power-short":
		press = pressATXPowerButton
	case "power-long":
		press = pressATXPowerButton
		duration = 5 * time.Second
	case "reset":
		press = pressATXResetButton
	default:
		return fmt.Errorf("invalid action: %s", action)
	}
	logger.Debug().Str("action", action).Msg("Executing ATX power action")
	events.Note("power.request", action)
	err := press(duration)
	if err != nil {
		events.Note("power.failed", action)
	}
	return err
}

type ATXState struct {
	Power             bool `json:"power"`
	HDD               bool `json:"hdd"`
	ATXStateAvailable bool `json:"atxStateAvailable"`
}

type GPIOLine struct {
	Chip       string `json:"chip"`
	Line       int    `json:"line"`
	ActiveHigh bool   `json:"active_high"`
}

type GPIOConfig struct {
	Power    GPIOLine `json:"power"`
	Reset    GPIOLine `json:"reset"`
	PowerLED GPIOLine `json:"power_led"`
	HDDLED   GPIOLine `json:"hdd_led"`
}

func rpcGetGPIOConfig() GPIOConfig { return currentConfig().GPIO }

func rpcSetGPIOConfig(settings GPIOConfig) error {
	return updateConfig(func(c *Config) error {
		c.GPIO = settings
		return nil
	})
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
