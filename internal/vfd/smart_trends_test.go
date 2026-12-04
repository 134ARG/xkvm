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

func TestTrendTemperatureGraphUsesZeroTo100Degrees(t *testing.T) {
	for _, metric := range []trendMetric{trendCPUTemp, trendGPUTemp} {
		for _, tt := range []struct {
			temperature float64
			height      uint8
		}{
			{0, 0}, {20, 1}, {40, 2}, {60, 3}, {80, 4}, {100, 5}, {120, 5},
		} {
			if got := trendLevel(metric, tt.temperature); got != tt.height {
				t.Errorf("temperature graph(%d, %v°C) = %d pixels, want %d", metric, tt.temperature, got, tt.height)
			}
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

func TestTrendFrameContainsActualValues(t *testing.T) {
	for _, tt := range []struct {
		name   string
		metric trendMetric
		sample childMetrics
		want   float64
	}{
		{"cpu", trendCPU, trendSample(80, 20, 0, 0, 0), 80},
		{"ram", trendRAM, trendSample(0, 39, 0, 0, 0), 39},
		{"gpu", trendGPU, trendSample(0, 20, 70, 0, 0), 70},
		{"cpu_temperature", trendCPUTemp, trendSample(0, 20, 0, 80, 0), 80},
		{"gpu_temperature", trendGPUTemp, trendSample(0, 20, 0, 0, 90), 90},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var state smartTrends
			frame := state.update(tt.sample, time.Unix(1000, 0))
			for _, item := range frame {
				if item.metric == tt.metric {
					if item.value != tt.want {
						t.Fatalf("display value = %v, want actual value %v", item.value, tt.want)
					}
					return
				}
			}
			t.Fatal("active metric missing from the shared display frame")
		})
	}
}

func TestTrendHiddenHistoryAndMinimumHold(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	state.update(trendSample(80, 20, 70, 0, 0), now)
	for second := 1; second <= 4; second++ {
		state.update(trendSample(80, 90, 70, 0, 0), now.Add(time.Duration(second)*time.Second))
		if state.contains(trendRAM) {
			t.Fatal("replaced a displayed metric before the five-second hold")
		}
	}
	if state.series[trendRAM].history[3] != 5 {
		t.Fatal("hidden RAM history was not recorded")
	}
	frame := state.update(trendSample(80, 90, 70, 0, 0), now.Add(5*time.Second))
	if !state.contains(trendRAM) {
		t.Fatal("sustained high RAM did not enter the display")
	}
	if state.slots[0] != trendCPU || state.slots[1] != trendGPU {
		t.Fatal("unchanged slots were reordered")
	}
	for _, line := range frame {
		if line.metric == trendRAM && line.levels[3] != 5 {
			t.Fatal("newly selected metric lost its background history")
		}
	}
}

func TestTrendRAMThresholdEntersIdleDisplay(t *testing.T) {
	for _, tt := range []struct {
		name  string
		usage float64
	}{
		{"at_threshold", 30}, {"reported_usage", 39},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var state smartTrends
			now := time.Unix(1000, 0)
			state.update(trendSample(5, 29.9, 0, 0, 0), now)
			if state.contains(trendRAM) {
				t.Fatal("RAM below the threshold entered the display")
			}
			for second := 1; second <= 10; second++ {
				state.update(trendSample(5, tt.usage, 0, 0, 0), now.Add(time.Duration(second)*time.Second))
				if second < 5 && state.contains(trendRAM) {
					t.Fatal("RAM ignored the minimum display hold")
				}
				if second >= 5 && !state.contains(trendRAM) {
					t.Fatal("RAM above the threshold did not stay visible over idle metrics")
				}
			}
		})
	}
}

func TestTrendRAMDoesNotDisplaceBusierMetrics(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	for second := 0; second <= 10; second++ {
		state.update(trendSample(80, 39, 90, 90, 100), now.Add(time.Duration(second)*time.Second))
		if state.contains(trendRAM) {
			t.Fatal("RAM displaced one of four busier metrics")
		}
	}
}

func TestTrendSwitchMarginAndNewSlotHold(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	state.update(trendSample(80, 20, 70, 0, 0), now)
	state.series[trendTX].valid, state.series[trendRX].valid = true, true
	state.series[trendCPUTemp] = trendSeries{valid: true, score: 14}
	state.choose(now.Add(10 * time.Second))
	state.choose(now.Add(11 * time.Second))
	if state.contains(trendCPUTemp) {
		t.Fatal("switched for a score difference smaller than the margin")
	}
	state.series[trendCPUTemp].score = 16
	state.choose(now.Add(12 * time.Second))
	if state.contains(trendCPUTemp) {
		t.Fatal("candidate entered without a confirmation interval")
	}
	state.choose(now.Add(13 * time.Second))
	if !state.contains(trendCPUTemp) {
		t.Fatal("stable candidate did not enter")
	}
	state.series[trendCPUTemp].score = 0
	state.series[trendGPUTemp] = trendSeries{valid: true, score: 100}
	state.choose(now.Add(14 * time.Second))
	state.choose(now.Add(15 * time.Second))
	if state.contains(trendGPUTemp) {
		t.Fatal("newly inserted slot did not receive its minimum hold")
	}
	state.choose(now.Add(18 * time.Second))
	if !state.contains(trendGPUTemp) {
		t.Fatal("strong candidate did not replace the expired weak slot")
	}
}

func TestTrendIdleFallback(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	state.update(trendSample(88, 20, 90, 80, 80), now)
	if !state.contains(trendCPUTemp) || !state.contains(trendGPUTemp) {
		t.Fatal("busy startup did not select the warm sensors")
	}
	for i := range state.series {
		state.series[i].score = 0
	}
	state.choose(now.Add(4 * time.Second))
	if !state.contains(trendCPUTemp) {
		t.Fatal("idle fallback ignored the minimum hold")
	}
	state.choose(now.Add(5 * time.Second))
	state.choose(now.Add(6 * time.Second))
	for _, metric := range defaultTrendSlots() {
		if !state.contains(metric) {
			t.Fatalf("idle display missing default metric %d", metric)
		}
	}
	if state.slots[0] != trendCPU || state.slots[1] != trendGPU {
		t.Fatal("idle fallback moved unchanged slots")
	}
}

func TestTrendPeakBucketsAndDisconnect(t *testing.T) {
	var state smartTrends
	now := time.Unix(1000, 0)
	state.update(trendSample(0, 20, 0, 0, 0), now)
	state.update(trendSample(100, 20, 0, 0, 0), now.Add(250*time.Millisecond))
	state.update(trendSample(0, 20, 0, 0, 0), now.Add(500*time.Millisecond))
	state.update(trendSample(0, 20, 0, 0, 0), now.Add(time.Second))
	if state.series[trendCPU].history[5] != 5 || state.series[trendCPU].history[6] != 0 {
		t.Fatal("short CPU peak did not survive in its completed bucket")
	}
	frame := state.update(childMetrics{}, now.Add(2*time.Second))
	for _, line := range frame {
		if line.metric != trendNone {
			t.Fatal("disconnected display retained a live label")
		}
	}
	state.update(trendSample(0, 20, 0, 0, 0), now.Add(3*time.Second))
	for _, level := range state.series[trendCPU].history {
		if level != 0 {
			t.Fatal("old history leaked into a new connection")
		}
	}
}
