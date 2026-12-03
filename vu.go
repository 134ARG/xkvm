package kvm

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/134ARG/xkvm/internal/vumeter"
)

const vuDJTransition = 500 * time.Millisecond

type VUChannelConfig struct {
	Chip    string `json:"chip"`
	Channel int    `json:"channel"`
	Mode    string `json:"mode"`
}

type VUConfig struct {
	Enabled bool            `json:"enabled"`
	DJMode  bool            `json:"djMode"`
	CPU     VUChannelConfig `json:"cpu"`
	RAM     VUChannelConfig `json:"ram"`
}

func defaultVUConfig() VUConfig {
	return VUConfig{
		CPU: VUChannelConfig{Chip: "/sys/class/pwm/pwmchip0", Channel: 0, Mode: vumeter.Scale100},
		RAM: VUChannelConfig{Chip: "/sys/class/pwm/pwmchip1", Channel: 0, Mode: vumeter.Scale100},
	}
}

func rpcGetPWMChips() ([]vumeter.Chip, error) {
	return vumeter.Chips()
}

func rpcGetVUConfig() (VUConfig, error) {
	configLock.Lock()
	defer configLock.Unlock()
	return config.VU, nil
}

func validateVUConfig(cfg VUConfig) error {
	for _, channel := range []VUChannelConfig{cfg.CPU, cfg.RAM} {
		if channel.Mode != vumeter.Scale100 && channel.Mode != vumeter.FullRange {
			return fmt.Errorf("invalid VU mode: %q", channel.Mode)
		}
		if channel.Channel < -1 {
			return fmt.Errorf("invalid PWM channel: %d", channel.Channel)
		}
		if channel.Chip == "" {
			continue
		}
		name := strings.TrimPrefix(filepath.Base(channel.Chip), "pwmchip")
		index, err := strconv.Atoi(name)
		if err != nil || index < 0 || channel.Chip != fmt.Sprintf("/sys/class/pwm/pwmchip%d", index) {
			return fmt.Errorf("invalid PWM chip: %q", channel.Chip)
		}
		if cfg.Enabled && channel.Channel >= 0 {
			count, err := vumeter.ChannelCount(channel.Chip)
			if err != nil {
				return fmt.Errorf("read PWM chip %s: %w", channel.Chip, err)
			}
			if channel.Channel >= count {
				return fmt.Errorf("PWM channel %d outside 0..%d on %s", channel.Channel, count-1, channel.Chip)
			}
		}
	}
	if cfg.CPU.Chip != "" && cfg.CPU.Channel >= 0 &&
		cfg.CPU.Chip == cfg.RAM.Chip && cfg.CPU.Channel == cfg.RAM.Channel {
		return fmt.Errorf("CPU and memory cannot share the same PWM channel")
	}
	return nil
}

func rpcSetVUConfig(vuConfig VUConfig) error {
	if err := validateVUConfig(vuConfig); err != nil {
		return err
	}
	if vuConfig.Enabled {
		configLock.Lock()
		port := config.HostMetricsListenPort
		configLock.Unlock()
		if err := startHostMetricsListener(port); err != nil {
			return err
		}
	}
	configLock.Lock()
	previous := config.VU
	config.VU = vuConfig
	configLock.Unlock()
	if err := SaveConfig(); err != nil {
		configLock.Lock()
		config.VU = previous
		configLock.Unlock()
		return err
	}
	return nil
}

var (
	vuStop = make(chan struct{})
	vuDone = make(chan struct{})
)

func initVU() {
	go runVUWorker()
}

func shutdownVU() {
	close(vuStop)
	<-vuDone
}

func runVUWorker() {
	defer close(vuDone)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	var outputs [2]*vumeter.Output
	var duties [2]float64
	var djBlend [2]float64
	var djStart time.Time
	var lastAttempt [2]time.Time
	var applied VUConfig
	closeOutputs := func() {
		for i, output := range outputs {
			if output != nil {
				if err := output.Close(); err != nil {
					logger.Warn().Err(err).Int("meter", i).Msg("failed to zero VU output")
				}
			}
			outputs[i] = nil
		}
		duties = [2]float64{}
		djBlend = [2]float64{}
		djStart = time.Time{}
		lastAttempt = [2]time.Time{}
	}
	defer closeOutputs()
	previousTick := time.Now()
	for {
		select {
		case <-vuStop:
			return
		case now := <-ticker.C:
			dt := now.Sub(previousTick).Seconds()
			previousTick = now
			cfg, _ := rpcGetVUConfig()
			// Release both old routes before opening new ones, including swaps.
			// Changing only the mode does not reinitialize the hardware.
			if cfg.Enabled != applied.Enabled || cfg.CPU.Chip != applied.CPU.Chip ||
				cfg.CPU.Channel != applied.CPU.Channel || cfg.RAM.Chip != applied.RAM.Chip ||
				cfg.RAM.Channel != applied.RAM.Channel {
				closeOutputs()
			}
			applied = cfg
			if !cfg.Enabled {
				continue
			}
			if cfg.DJMode && djStart.IsZero() {
				djStart = now
			}
			var djTargets [2]float64
			if !djStart.IsZero() {
				djTargets = vumeter.DJDuties(now.Sub(djStart))
			}
			metrics, _ := rpcGetVFDHostMetrics()
			fresh := metrics.Connected && metrics.UpdatedAt > 0 && now.UnixMilli()-metrics.UpdatedAt <= 3000
			values := [2]*float64{metrics.CPUUtil, metrics.RAMUtil}
			for i, channel := range [2]VUChannelConfig{cfg.CPU, cfg.RAM} {
				if channel.Chip == "" || channel.Channel < 0 {
					continue
				}
				if outputs[i] == nil {
					if now.Sub(lastAttempt[i]) < 2*time.Second {
						continue
					}
					lastAttempt[i] = now
					output, err := vumeter.Open(channel.Chip, channel.Channel)
					if err != nil {
						logger.Warn().Err(err).Str("chip", channel.Chip).Int("channel", channel.Channel).Msg("failed to initialize VU output")
						continue
					}
					outputs[i] = output
					duties[i] = 0
					djBlend[i] = 0
				}
				target := 0.0
				if fresh && values[i] != nil {
					target = vumeter.Duty(*values[i], channel.Mode)
				}
				tau := 0.5
				if i == 0 && target > duties[i] {
					tau = 0.2
				}
				duties[i] += (target - duties[i]) * (1 - math.Exp(-dt/tau))
				if target == 0 && duties[i] < 0.05 {
					duties[i] = 0
				}
				// Keep following metrics behind DJ mode so exiting returns to the
				// latest reading. Only the transition blends; the sine wave itself
				// bypasses the per-meter smoothing to preserve its phase and range.
				step := dt / vuDJTransition.Seconds()
				if cfg.DJMode {
					djBlend[i] = math.Min(1, djBlend[i]+step)
				} else {
					djBlend[i] = math.Max(0, djBlend[i]-step)
				}
				blend := djBlend[i] * djBlend[i] * (3 - 2*djBlend[i])
				duty := duties[i]*(1-blend) + djTargets[i]*blend
				if err := outputs[i].Set(duty); err != nil {
					logger.Warn().Err(err).Str("chip", channel.Chip).Int("channel", channel.Channel).Msg("failed to update VU output")
					_ = outputs[i].Close()
					outputs[i] = nil
					djBlend[i] = 0
					lastAttempt[i] = now
				}
			}
			if !cfg.DJMode && djBlend == [2]float64{} {
				djStart = time.Time{}
			}
		}
	}
}
