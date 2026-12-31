package kvm

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/warthog618/go-gpiocdev"
)

var (
	// ATX LED state is written by the single runATXControl poller and read from
	// RPC/event goroutines; atomics keep those reads/writes race-free.
	ledHDDState       atomic.Bool
	ledPWRState       atomic.Bool
	atxStateAvailable atomic.Bool
)

func runATXControl(ctx context.Context) {
	atxLogger.Info().Msg("ATX control polling started")

	prevPWR := false
	prevHDD := false
	prevAvailable := false

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			atxLogger.Info().Msg("ATX control polling stopped")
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
		atxLogger.Trace().Err(err).Str("chip", chip).Int("line", line).Msg("failed to request GPIO input line")
		return false, false
	}
	defer l.Close()

	val, err := l.Value()
	if err != nil {
		atxLogger.Trace().Err(err).Str("chip", chip).Int("line", line).Msg("failed to read GPIO input value")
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

	atxLogger.Info().Str("chip", chip).Int("line", line).Dur("duration", duration).Bool("activeHigh", activeHigh).Msg("GPIO pulse complete")
	return nil
}

// discoverGPIOChips returns all GPIO character devices found on the system.
// Uses chardev ioctl via go-gpiocdev for chip info (works without sysfs).
func discoverGPIOChips() []HardwarePort {
	chips, err := filepath.Glob("/dev/gpiochip*")
	if err != nil {
		atxLogger.Warn().Err(err).Msg("failed to glob GPIO chips")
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
		atxLogger.Warn().Err(err).Str("chip", chipPath).Msg("failed to open GPIO chip")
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
