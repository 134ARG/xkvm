package kvm

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/134ARG/xkvm/internal/vumeter"
)

func TestVUMeterConfigRoundTrip(t *testing.T) {
	cfg := defaultVUConfig()
	cfg.Meters[0].Source, cfg.Meters[1].Source = vumeter.SourceGPU, vumeter.SourceTX
	cfg.Meters[0].Chip = "/sys/class/pwm/pwmchip4"
	cfg.Meters[1].Channel = 1
	cfg.DJMode = true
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
	cfg.Meters[0].Source, cfg.Meters[1].Source = vumeter.SourceGPU, vumeter.SourceGPU
	if err := validateVUConfig(cfg); err != nil {
		t.Fatalf("two meters cannot select the same source: %v", err)
	}
	cfg.Meters[1] = cfg.Meters[0]
	if err := validateVUConfig(cfg); err == nil {
		t.Fatal("accepted two meters sharing one PWM output")
	}
	cfg = defaultVUConfig()
	cfg.Meters[0].Source = "invalid"
	if err := validateVUConfig(cfg); err == nil {
		t.Fatal("accepted an unknown source")
	}
}

func TestVUSourceRouting(t *testing.T) {
	metrics := HostMetrics{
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
		if got := vuSourceLevel(tt.source, HostMetrics{}, 0, 0); got != 0 {
			t.Errorf("missing %s did not return to zero", tt.source)
		}
	}
}

func TestNoImplicitPWMOnInvalidRoutes(t *testing.T) {
	useTestConfig(t, t.TempDir())
	meter := `{"chip":"/sys/class/pwm/pwmchip0","channel":0,"mode":"scale_100","source":"cpu"}`
	for _, raw := range []string{
		`{"enabled":true}`,
		`{"enabled":true,"meters":[` + meter + `]}`,
		`{"enabled":true,"meters":[` + meter + `,` + meter + `]}`,
		`{"enabled":true,"meters":[` + meter + `,{"chip":"","channel":-1,"mode":"scale_100","source":"ram"},` + meter + `]}`,
	} {
		if err := os.WriteFile(configPath, []byte(`{"auth":{"mode":"noPassword"},"vu":`+raw+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		liveConfig.Store(nil)
		LoadConfig()
		if currentConfig().VU.Enabled || currentConfig().Auth.Mode != "noPassword" {
			t.Fatalf("bad routes must disable only the meters: %s", raw)
		}
	}
}
