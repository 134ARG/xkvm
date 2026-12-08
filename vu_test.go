package kvm

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/134ARG/xkvm/internal/vumeter"
)

func TestVULegacyConfigKeepsRoutes(t *testing.T) {
	var cfg VUConfig
	if err := json.Unmarshal([]byte(`{"cpu":{"chip":"/sys/class/pwm/pwmchip4","channel":1,"mode":"full_range"},"ram":{"chip":"/sys/class/pwm/pwmchip2","channel":0,"mode":"scale_100"}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg = cfg.withDefaultSources()
	if cfg.CPU.Source != vumeter.SourceCPU || cfg.RAM.Source != vumeter.SourceRAM ||
		cfg.CPU.Chip != "/sys/class/pwm/pwmchip4" || cfg.CPU.Channel != 1 || cfg.CPU.Mode != vumeter.FullRange ||
		cfg.RAM.Chip != "/sys/class/pwm/pwmchip2" || cfg.RAM.Channel != 0 || cfg.RAM.Mode != vumeter.Scale100 {
		t.Fatalf("legacy source defaults changed saved routes: %+v", cfg)
	}
	cfg.CPU.Source, cfg.RAM.Source = vumeter.SourceGPU, vumeter.SourceTX
	if got := cfg.withDefaultSources(); got != cfg {
		t.Fatal("defaults overwrote explicit data sources")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var restored VUConfig
	if err := json.Unmarshal(data, &restored); err != nil || restored != cfg {
		t.Fatalf("source selections did not round-trip: %v", err)
	}
}

func TestVUSourceValidation(t *testing.T) {
	cfg := defaultVUConfig()
	cfg.CPU.Source, cfg.RAM.Source = vumeter.SourceGPU, vumeter.SourceGPU
	if err := validateVUConfig(cfg); err != nil {
		t.Fatalf("two meters cannot select the same source: %v", err)
	}
	cfg.RAM = cfg.CPU
	if err := validateVUConfig(cfg); err == nil {
		t.Fatal("accepted two meters sharing one PWM output")
	}
	cfg = defaultVUConfig()
	cfg.CPU.Source = "invalid"
	if err := validateVUConfig(cfg); err == nil {
		t.Fatal("accepted an unknown source")
	}
}

func TestVUSourceRouting(t *testing.T) {
	metrics := VFDHostMetrics{
		CPUUtil: ptr(25.0), RAMUtil: ptr(39.0), GPUUtil: ptr(85.0),
		CPUTemp: ptr(60.0), GPUTemp: ptr(75.0),
	}
	for _, tt := range []struct {
		source string
		want   float64
	}{
		{vumeter.SourceCPU, 25}, {vumeter.SourceRAM, 39}, {vumeter.SourceGPU, 85},
		{vumeter.SourceCPUTemp, 60}, {vumeter.SourceGPUTemp, 75},
		{vumeter.SourceTX, 100}, {vumeter.SourceRX, math.Log(2) / math.Log(126) * 100},
	} {
		if got := vuSourceLevel(tt.source, metrics, 125_000_000, 1_000_000); math.Abs(got-tt.want) > 0.0001 {
			t.Errorf("route %s selected %v, want %v", tt.source, got, tt.want)
		}
		if got := vuSourceLevel(tt.source, VFDHostMetrics{}, 0, 0); got != 0 {
			t.Errorf("missing %s did not return to zero", tt.source)
		}
	}
}
