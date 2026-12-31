package kvm

import (
	"os"
	"testing"

	"github.com/134ARG/xkvm/internal/vumeter"
)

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
