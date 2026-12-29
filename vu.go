package kvm

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/134ARG/xkvm/internal/vumeter"
)

const vuDJTransition = 500 * time.Millisecond

type VUMeterConfig struct {
	Chip    string `json:"chip"`
	Channel int    `json:"channel"`
	Mode    string `json:"mode"`
	Source  string `json:"source"`
}

// The JSON decoder otherwise silently discards a third route or pads a
// missing one with zeroes. Invalid pairs are never allowed to drive PWM.
type VUMeters [2]VUMeterConfig

func (m *VUMeters) UnmarshalJSON(data []byte) error {
	var entries []VUMeterConfig
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	if len(entries) != len(m) {
		*m = VUMeters{} // Disabled by the file loader; rejected by the RPC validator.
		return nil
	}
	copy(m[:], entries)
	return nil
}

type VUConfig struct {
	Enabled bool     `json:"enabled"`
	DJMode  bool     `json:"dj_mode"`
	Meters  VUMeters `json:"meters"`
}

func defaultVUConfig() VUConfig {
	return VUConfig{Meters: VUMeters{
		{Chip: "/sys/class/pwm/pwmchip0", Channel: 0, Mode: vumeter.Scale100, Source: vumeter.SourceCPU},
		{Chip: "/sys/class/pwm/pwmchip1", Channel: 0, Mode: vumeter.Scale100, Source: vumeter.SourceRAM},
	}}
}

func rpcGetPWMChips() ([]vumeter.Chip, error) {
	return vumeter.Chips()
}

func rpcGetVUConfig() VUConfig { return currentConfig().VU }

// Loading a saved route must not depend on a controller being online.
func validateVURoutes(cfg VUConfig) error {
	for _, meter := range cfg.Meters {
		if !vumeter.ValidSource(meter.Source) {
			return fmt.Errorf("invalid VU data source: %q", meter.Source)
		}
		if meter.Mode != vumeter.Scale100 && meter.Mode != vumeter.FullRange {
			return fmt.Errorf("invalid VU mode: %q", meter.Mode)
		}
		if meter.Channel < -1 {
			return fmt.Errorf("invalid PWM channel: %d", meter.Channel)
		}
		if meter.Chip == "" {
			continue
		}
		name := strings.TrimPrefix(filepath.Base(meter.Chip), "pwmchip")
		index, err := strconv.Atoi(name)
		if err != nil || index < 0 || meter.Chip != fmt.Sprintf("/sys/class/pwm/pwmchip%d", index) {
			return fmt.Errorf("invalid PWM chip: %q", meter.Chip)
		}
	}
	a, b := cfg.Meters[0], cfg.Meters[1]
	if a.Chip != "" && a.Channel >= 0 && a.Chip == b.Chip && a.Channel == b.Channel {
		return fmt.Errorf("VU meters cannot share the same PWM channel")
	}
	return nil
}

func validateVUConfig(cfg VUConfig) error {
	if err := validateVURoutes(cfg); err != nil {
		return err
	}
	for _, meter := range cfg.Meters {
		if !cfg.Enabled || meter.Chip == "" || meter.Channel < 0 {
			continue
		}
		count, err := vumeter.ChannelCount(meter.Chip)
		if err != nil {
			return fmt.Errorf("read PWM chip %s: %w", meter.Chip, err)
		}
		if meter.Channel >= count {
			return fmt.Errorf("PWM channel %d outside 0..%d on %s", meter.Channel, count-1, meter.Chip)
		}
	}
	return nil
}

func rpcSetVUConfig(vuConfig VUConfig) error {
	if err := validateVUConfig(vuConfig); err != nil {
		return err
	}
	// Bind a new listener only if needed. Do not start serving until the
	// config commits; an existing listener stays on its original port.
	hostMetricsListener.Lock()
	defer hostMetricsListener.Unlock()
	var listener net.Listener
	err := updateConfig(func(c *Config) error {
		if vuConfig.Enabled && hostMetricsListener.listener == nil {
			var err error
			listener, err = listenHostMetrics(c.HostMetrics.ListenPort)
			if err != nil {
				return err
			}
		}
		c.VU = vuConfig
		return nil
	})
	if listener != nil {
		if err != nil {
			_ = listener.Close()
		} else {
			serveHostMetrics(listener)
		}
	}
	return err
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

func vuSourceLevel(source string, metrics HostMetrics, tx, rx float64) float64 {
	var value *float64
	switch source {
	case vumeter.SourceCPU:
		value = metrics.CPUUtil
	case vumeter.SourceRAM:
		value = metrics.RAMUtil
	case vumeter.SourceGPU:
		value = metrics.GPUUtil
	case vumeter.SourceCPUTemp:
		value = metrics.CPUTemp
	case vumeter.SourceGPUTemp:
		value = metrics.GPUTemp
	case vumeter.SourceTX:
		return vumeter.SourceLevel(source, tx)
	case vumeter.SourceRX:
		return vumeter.SourceLevel(source, rx)
	}
	if value == nil {
		return 0
	}
	return vumeter.SourceLevel(source, *value)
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
	var txRate, rxRate vumeter.Rate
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
			cfg := currentConfig().VU
			// Release both old routes before opening new ones, including swaps.
			// Changing only the source or mode does not reinitialize the hardware.
			routesChanged := cfg.Enabled != applied.Enabled
			for i, meter := range cfg.Meters {
				prev := applied.Meters[i]
				if meter.Chip != prev.Chip || meter.Channel != prev.Channel {
					routesChanged = true
				}
			}
			if routesChanged {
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
			metrics := currentHostMetrics()
			fresh := metrics.Connected && metrics.UpdatedAt > 0 && now.UnixMilli()-metrics.UpdatedAt <= 3000
			var tx, rx float64
			if fresh {
				tx = txRate.Update(metrics.NetTxBytes, metrics.UpdatedAt)
				rx = rxRate.Update(metrics.NetRxBytes, metrics.UpdatedAt)
			} else {
				txRate, rxRate = vumeter.Rate{}, vumeter.Rate{}
			}
			for i, meter := range cfg.Meters {
				if meter.Chip == "" || meter.Channel < 0 {
					continue
				}
				if outputs[i] == nil {
					if now.Sub(lastAttempt[i]) < 2*time.Second {
						continue
					}
					lastAttempt[i] = now
					output, err := vumeter.Open(meter.Chip, meter.Channel)
					if err != nil {
						logger.Warn().Err(err).Str("chip", meter.Chip).Int("channel", meter.Channel).Msg("failed to initialize VU output")
						continue
					}
					outputs[i] = output
					duties[i] = 0
					djBlend[i] = 0
				}
				target := 0.0
				if fresh {
					target = vumeter.Duty(vuSourceLevel(meter.Source, metrics, tx, rx), meter.Mode)
				}
				tau := 0.5
				if target > duties[i] {
					switch meter.Source {
					case vumeter.SourceCPU, vumeter.SourceGPU, vumeter.SourceTX, vumeter.SourceRX:
						tau = 0.2
					}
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
					logger.Warn().Err(err).Str("chip", meter.Chip).Int("channel", meter.Channel).Msg("failed to update VU output")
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
