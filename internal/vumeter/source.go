package vumeter

import "math"

const (
	SourceCPU     = "cpu"
	SourceRAM     = "ram"
	SourceGPU     = "gpu"
	SourceCPUTemp = "cpu_temp"
	SourceGPUTemp = "gpu_temp"
	SourceTX      = "net_tx"
	SourceRX      = "net_rx"
)

func ValidSource(source string) bool {
	switch source {
	case SourceCPU, SourceRAM, SourceGPU, SourceCPUTemp, SourceGPUTemp, SourceTX, SourceRX:
		return true
	default:
		return false
	}
}

// SourceLevel converts actual usage, degrees Celsius or bytes/second to 0..100.
// Temperature uses 0..100 C; network matches the VFD's logarithmic 1 Gbps scale.
func SourceLevel(source string, value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0
	}
	if source == SourceTX || source == SourceRX {
		value = math.Log1p(value/1_000_000) / math.Log1p(125) * 100
	}
	return math.Min(value, 100)
}

// Rate tracks a cumulative byte counter using telemetry timestamps, not PWM
// ticks. Repeated reads of one sample keep its rate until a new sample arrives.
type Rate struct {
	at    int64
	count float64
	value float64
}

func (r *Rate) Update(count *float64, at int64) float64 {
	if count == nil || math.IsNaN(*count) || math.IsInf(*count, 0) || *count < 0 || at <= 0 {
		*r = Rate{}
		return 0
	}
	if at == r.at {
		return r.value
	}
	r.value = 0
	dt := float64(at-r.at) / 1000
	if r.at > 0 && dt > 0 && dt <= 3 && *count >= r.count {
		r.value = (*count - r.count) / dt
	}
	r.at, r.count = at, *count
	return r.value
}
