package vumeter

import (
	"math"
	"testing"
)

func TestSourceLevels(t *testing.T) {
	for _, tt := range []struct {
		source string
		value  float64
		want   float64
	}{
		{SourceCPU, 75, 75}, {SourceRAM, 39, 39}, {SourceGPU, 85, 85},
		{SourceCPUTemp, 60, 60}, {SourceGPUTemp, 120, 100},
		{SourceTX, 0, 0}, {SourceTX, 125_000_000, 100},
		{SourceRX, 1_000_000, math.Log(2) / math.Log(126) * 100},
		{SourceRX, 250_000_000, 100},
	} {
		if !ValidSource(tt.source) {
			t.Fatalf("rejected source %q", tt.source)
		}
		if got := SourceLevel(tt.source, tt.value); math.Abs(got-tt.want) > 0.0001 {
			t.Errorf("SourceLevel(%s, %v) = %v, want %v", tt.source, tt.value, got, tt.want)
		}
	}
	for _, source := range []string{SourceCPU, SourceRAM, SourceGPU, SourceCPUTemp, SourceGPUTemp, SourceTX, SourceRX} {
		for _, invalid := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
			if got := SourceLevel(source, invalid); got != 0 {
				t.Errorf("unsafe source level for %s/%v: %v", source, invalid, got)
			}
		}
		for _, mode := range []string{Scale100, FullRange} {
			var last float64
			for i := 0; i <= 100; i++ {
				value := float64(i)
				if source == SourceTX || source == SourceRX {
					value *= 1_250_000
				}
				duty := Duty(SourceLevel(source, value), mode)
				if duty < last || duty > 97 {
					t.Fatalf("source/LUT mapping exceeded calibrated travel: %s/%s/%v", source, mode, duty)
				}
				last = duty
			}
		}
	}
	if ValidSource("") || ValidSource("invalid") {
		t.Fatal("accepted an unknown source")
	}
}

func TestRateUsesTelemetryTime(t *testing.T) {
	var rate Rate
	count := 1_000_000.0
	if got := rate.Update(&count, 1000); got != 0 {
		t.Fatal("first cumulative counter generated a rate")
	}
	count += 250_000
	if got := rate.Update(&count, 1250); got != 1_000_000 {
		t.Fatalf("wrong telemetry rate: %v", got)
	}
	for range 5 {
		if got := rate.Update(&count, 1250); got != 1_000_000 {
			t.Fatal("PWM polling changed the rate without a new telemetry sample")
		}
	}
	if got := rate.Update(&count, 1500); got != 0 {
		t.Fatal("idle traffic retained the previous rate")
	}
	count += 500_000
	if got := rate.Update(&count, 2000); got != 1_000_000 {
		t.Fatal("rate ignored variable telemetry intervals")
	}
}

func TestRateResetAndMissingData(t *testing.T) {
	var rate Rate
	count := 125_000_000.0
	rate.Update(&count, 1000)
	count = 0
	if got := rate.Update(&count, 1250); got != 0 {
		t.Fatal("counter rollback produced a rate")
	}
	count = 1_000_000
	if got := rate.Update(&count, 1500); got != 4_000_000 {
		t.Fatal("failed to resume after a counter reset")
	}
	count = 126_000_000
	if got := rate.Update(&count, 5000); got != 0 {
		t.Fatal("stale sample gap did not reset the baseline")
	}
	count += 250_000
	if got := rate.Update(&count, 5250); got != 1_000_000 {
		t.Fatal("failed to resume from a stale gap")
	}
	if got := rate.Update(&count, 5200); got != 0 {
		t.Fatal("backwards timestamp produced a rate")
	}
	negative, nan, infinite := -1.0, math.NaN(), math.Inf(1)
	for _, invalid := range []*float64{nil, &negative, &nan, &infinite} {
		if got := rate.Update(invalid, 5500); got != 0 {
			t.Fatal("unavailable counter produced a rate")
		}
		if got := rate.Update(&count, 5750); got != 0 {
			t.Fatal("unavailable counter did not reset the baseline")
		}
	}
	rate.Update(nil, 0) // The worker clears rate state on disconnect or stale data.
	count += 125_000_000
	if got := rate.Update(&count, 6000); got != 0 {
		t.Fatal("reconnection used the old counter baseline")
	}
}
