package vfd

import (
	"math"
	"testing"
	"time"
)

func trendPtr(value float64) *float64 { return &value }

func trendSample(cpu, ram, gpu, cpuTemp, gpuTemp float64) childMetrics {
	return childMetrics{
		CPUUtil: trendPtr(cpu), RAMUtil: trendPtr(ram), GPUUtil: trendPtr(gpu),
		CPUTemp: trendPtr(cpuTemp), GPUTemp: trendPtr(gpuTemp),
		NetRxBytes: trendPtr(0), NetTxBytes: trendPtr(0), Connected: true,
	}
}

func TestTrendNormalization(t *testing.T) {
	for _, tt := range []struct {
		metric trendMetric
		value  float64
		score  float64
	}{
		{trendCPU, 80, 80}, {trendGPU, 100, 100},
		{trendRAM, 20, 0}, {trendRAM, 29.9, 0},
		{trendRAM, 30, 31.578947}, {trendRAM, 39, 41.052632},
		{trendRAM, 95, 100}, {trendRAM, 100, 100},
		{trendCPUTemp, 50, 0}, {trendCPUTemp, 72.5, 50}, {trendCPUTemp, 95, 100},
		{trendGPUTemp, 60, 0}, {trendGPUTemp, 82.5, 50}, {trendGPUTemp, 105, 100},
		{trendRX, 62_500_000, 50}, {trendTX, 125_000_000, 100},
	} {
		if got := trendScore(tt.metric, tt.value); math.Abs(got-tt.score) > 0.001 {
			t.Errorf("score(%d, %v) = %v, want %v", tt.metric, tt.value, got, tt.score)
		}
	}
	for metric := trendMetric(0); metric < trendMetricCount; metric++ {
		for _, value := range []float64{0, 1, 50, 100, 125_000_000, 1e12} {
			if level := trendLevel(metric, value); level > 5 {
				t.Fatalf("out-of-bounds pixel height: %d", level)
			}
		}
	}
	for _, value := range []*float64{nil, trendPtr(-1), trendPtr(math.NaN()), trendPtr(math.Inf(1))} {
		if _, valid := trendValue(value); valid {
			t.Errorf("accepted unavailable value %v", value)
		}
	}
}

func TestTrendNetworkBaselineAndReset(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	sample := trendSample(5, 20, 0, 0, 0)
	sample.NetRxBytes, sample.NetTxBytes = trendPtr(10), trendPtr(20)
	state.update(sample, now)
	if state.series[trendRX].valid || state.series[trendTX].valid {
		t.Fatal("first cumulative counter was treated as a rate")
	}
	sample.NetRxBytes, sample.NetTxBytes = trendPtr(125_000_010), trendPtr(62_500_020)
	frame := state.update(sample, now.Add(time.Second))
	if state.series[trendRX].score != 100 || state.series[trendTX].score != 50 {
		t.Fatalf("wrong 1 Gbps normalization: RX=%v TX=%v", state.series[trendRX].score, state.series[trendTX].score)
	}
	if frame[2].metric != trendTX || frame[2].value != 62_500_000 ||
		frame[3].metric != trendRX || frame[3].value != 125_000_000 {
		t.Fatal("network numbers did not retain the actual byte rates")
	}
	sample.NetRxBytes, sample.NetTxBytes = trendPtr(0), trendPtr(0)
	state.update(sample, now.Add(2*time.Second))
	if state.series[trendRX].valid || state.series[trendTX].valid {
		t.Fatal("counter reset produced a bogus rate")
	}
	sample.NetRxBytes, sample.NetTxBytes = trendPtr(1_000_000), trendPtr(1_000_000)
	state.update(sample, now.Add(3*time.Second))
	if math.Abs(state.series[trendRX].score-0.8) > 0.001 {
		t.Fatalf("did not resume from reset counter: %v", state.series[trendRX].score)
	}
}

func TestTrendMinimumHold(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	state.update(trendSample(80, 20, 70, 0, 0), now)
	for second := 1; second <= 4; second++ {
		state.update(trendSample(80, 90, 70, 0, 0), now.Add(time.Duration(second)*time.Second))
		if state.contains(trendRAM) {
			t.Fatal("replaced a displayed metric before the five-second hold")
		}
	}
	frame := state.update(trendSample(80, 90, 70, 0, 0), now.Add(5*time.Second))
	if !state.contains(trendRAM) {
		t.Fatal("sustained high RAM did not enter the display")
	}
	for _, line := range frame {
		if line.metric == trendRAM && line.value != 90 {
			t.Fatal("newly selected RAM did not show the actual percentage")
		}
	}
}
