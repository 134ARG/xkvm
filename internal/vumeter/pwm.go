// Package vumeter drives the calibrated PWM VU meters through Linux sysfs.
package vumeter

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	Scale100  = "scale_100"
	FullRange = "full_range"
	periodNS  = 1_000_000 // The calibration was measured at 1 kHz, normal polarity.
)

type point struct{ util, duty float64 }

// Visually measured percentage marks; interpolate between measured points.
var scale100LUT = [...]point{
	{0, 0}, {10, 5}, {20, 8}, {40, 14}, {50, 18},
	{60, 23}, {70, 28}, {80, 33}, {90, 38}, {100, 43},
}

// The same calibration, extended through +6 dB and normalized to 0..100%.
// +6 dB is 10^(6/20) times the original percentage scale: 0 dB is now
// 50.1187% utilization, and +6 dB (97% duty) is 100% utilization.
var fullRangeLUT = [...]point{
	{0, 0}, {5.0119, 5}, {10.0237, 8}, {20.0475, 14},
	{25.0594, 18}, {30.0712, 23}, {35.0831, 28}, {40.0950, 33},
	{45.1069, 38}, {50.1187, 43}, {56.2341, 49}, {63.0957, 55},
	{70.7946, 63}, {79.4328, 73}, {89.1251, 84}, {100, 97},
}

func Duty(util float64, mode string) float64 {
	if math.IsNaN(util) || util <= 0 {
		return 0
	}
	util = math.Min(util, 100)
	lut := scale100LUT[:]
	if mode == FullRange {
		lut = fullRangeLUT[:]
	}
	for i := 1; i < len(lut); i++ {
		if util <= lut[i].util {
			a, b := lut[i-1], lut[i]
			return a.duty + (b.duty-a.duty)*(util-a.util)/(b.util-a.util)
		}
	}
	return lut[len(lut)-1].duty
}

// DJDuties returns two opposing sine waves over a two-second cycle. The
// calibrated 8..84% duty range leaves room before both mechanical end stops.
func DJDuties(elapsed time.Duration) [2]float64 {
	const period = 2 * time.Second
	swing := 38 * math.Sin(2*math.Pi*float64(elapsed%period)/float64(period))
	return [2]float64{46 + swing, 46 - swing}
}

type Chip struct {
	Path     string `json:"path"`
	Channels int    `json:"channels"`
}

func Chips() ([]Chip, error) {
	paths, err := filepath.Glob("/sys/class/pwm/pwmchip*")
	if err != nil {
		return nil, err
	}
	chips := make([]Chip, 0, len(paths))
	for _, path := range paths {
		if count, err := ChannelCount(path); err == nil {
			chips = append(chips, Chip{Path: path, Channels: count})
		}
	}
	return chips, nil
}

func ChannelCount(chip string) (int, error) {
	data, err := os.ReadFile(filepath.Join(chip, "npwm"))
	if err != nil {
		return 0, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || count <= 0 {
		return 0, fmt.Errorf("invalid PWM channel count at %s", chip)
	}
	return count, nil
}

type Output struct {
	path     string
	lastDuty int
}

func Open(chip string, channel int) (*Output, error) {
	count, err := ChannelCount(chip)
	if err != nil {
		return nil, err
	}
	if channel < 0 || channel >= count {
		return nil, fmt.Errorf("PWM channel %d outside 0..%d", channel, count-1)
	}
	path := filepath.Join(chip, fmt.Sprintf("pwm%d", channel))
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := write(chip, "export", strconv.Itoa(channel)); err != nil {
			return nil, err
		}
		// sysfs may create the channel directory shortly after export returns.
		for i := 0; i < 20; i++ {
			if _, err := os.Stat(path); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if err := write(path, "enable", "0"); err != nil {
		return nil, err
	}
	period, err := os.ReadFile(filepath.Join(path, "period"))
	if err != nil {
		return nil, err
	}
	// On a fresh channel period is zero; otherwise clear the old duty before
	// changing period so duty_cycle never exceeds the new period.
	if strings.TrimSpace(string(period)) != "0" {
		if err := write(path, "duty_cycle", "0"); err != nil {
			return nil, err
		}
	}
	for _, setting := range [][2]string{
		{"period", strconv.Itoa(periodNS)}, {"duty_cycle", "0"},
		{"polarity", "normal"}, {"enable", "1"},
	} {
		if err := write(path, setting[0], setting[1]); err != nil {
			return nil, err
		}
	}
	return &Output{path: path}, nil
}

func (o *Output) Set(duty float64) error {
	if math.IsNaN(duty) || math.IsInf(duty, 0) {
		return fmt.Errorf("invalid PWM duty: %v", duty)
	}
	ns := int(math.Round(math.Max(0, math.Min(100, duty)) * periodNS / 100))
	if ns == o.lastDuty {
		return nil
	}
	if err := write(o.path, "duty_cycle", strconv.Itoa(ns)); err != nil {
		return err
	}
	o.lastDuty = ns
	return nil
}

func (o *Output) Close() error {
	// Keep enabled at zero duty: a disabled PWM does not guarantee a low level.
	if err := write(o.path, "duty_cycle", "0"); err != nil {
		return err
	}
	o.lastDuty = 0
	return nil
}

func write(path, name, value string) error {
	return os.WriteFile(filepath.Join(path, name), []byte(value+"\n"), 0644)
}
