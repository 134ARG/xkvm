package vfd

import (
	"math"
	"time"
)

type trendMetric int

const (
	trendCPU trendMetric = iota
	trendRAM
	trendGPU
	trendCPUTemp
	trendGPUTemp
	trendTX
	trendRX
	trendMetricCount
	trendNone trendMetric = -1
)

const (
	trendColumns       = 7
	trendLinkBytesSec  = 125_000_000.0 // The host's 1 Gbit/s link.
	trendSwitchMargin  = 15.0
	trendIdleScore     = 20.0
	trendMinimumHold   = 5 * time.Second
	trendCandidateHold = time.Second
)

type smartTrend struct {
	metric trendMetric
	value  float64
	levels [trendColumns]uint8
}

type trendSeries struct {
	valid   bool
	value   float64
	score   float64
	history [trendColumns]uint8
}

// Consumes every telemetry sample, even while another theme is on screen.
type smartTrends struct {
	series         [trendMetricCount]trendSeries
	slots          [4]trendMetric
	shownAt        [4]time.Time
	candidate      trendMetric
	candidateSince time.Time
	lastEvaluation time.Time
	lastHistory    time.Time
	lastSample     time.Time
	previousRX     float64
	previousTX     float64
	networkReady   bool
	connected      bool
}

func defaultTrendSlots() [4]trendMetric {
	return [4]trendMetric{trendCPU, trendGPU, trendTX, trendRX}
}

func trendClamp(value float64) float64 {
	return math.Max(0, math.Min(100, value))
}

// These are display-attention ranges, not temperature or memory alarm limits.
func trendScore(metric trendMetric, value float64) float64 {
	switch metric {
	case trendRAM:
		if value < 30 {
			return 0
		}
		return trendClamp(value / 95 * 100)
	case trendCPUTemp:
		return trendClamp((value - 50) / 45 * 100)
	case trendGPUTemp:
		return trendClamp((value - 60) / 45 * 100)
	case trendTX, trendRX:
		return trendClamp(value / trendLinkBytesSec * 100)
	default:
		return trendClamp(value)
	}
}

func trendLevel(metric trendMetric, value float64) uint8 {
	level := trendClamp(value)
	switch metric {
	case trendTX, trendRX:
		// Lower traffic remains visible; selection uses linear link usage.
		level = trendClamp(math.Log1p(value/1_000_000) / math.Log1p(trendLinkBytesSec/1_000_000) * 100)
	}
	return uint8(math.Round(level / 20))
}

func trendValue(value *float64) (float64, bool) {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return 0, false
	}
	return *value, true
}

func (s *smartTrends) update(metrics childMetrics, now time.Time) [4]smartTrend {
	if !metrics.Connected {
		*s = smartTrends{}
		return s.frame()
	}
	initial := !s.connected
	if initial {
		*s = smartTrends{connected: true, slots: defaultTrendSlots(), candidate: trendNone,
			lastHistory: now, lastEvaluation: now}
		for i := range s.shownAt {
			s.shownAt[i] = now
		}
	}
	var values [trendMetricCount]float64
	var valid [trendMetricCount]bool
	for metric, value := range []*float64{metrics.CPUUtil, metrics.RAMUtil, metrics.GPUUtil, metrics.CPUTemp, metrics.GPUTemp} {
		values[metric], valid[metric] = trendValue(value)
		if (metric == int(trendCPUTemp) || metric == int(trendGPUTemp)) && values[metric] == 0 {
			valid[metric] = false // The current host agent reports missing temperatures as zero.
		}
	}
	dt := now.Sub(s.lastSample).Seconds()
	rx, rxOK := trendValue(metrics.NetRxBytes)
	tx, txOK := trendValue(metrics.NetTxBytes)
	if rxOK && txOK {
		if s.networkReady && dt > 0 && dt <= 5 && rx >= s.previousRX && tx >= s.previousTX {
			values[trendRX] = (rx - s.previousRX) / dt
			values[trendTX] = (tx - s.previousTX) / dt
			valid[trendRX], valid[trendTX] = true, true
		}
		s.previousRX, s.previousTX = rx, tx
	}
	s.networkReady = rxOK && txOK
	s.lastSample = now

	// Six completed one-second peak buckets plus the current live bucket.
	if steps := int(now.Sub(s.lastHistory) / time.Second); steps > 0 {
		for i := range s.series {
			history := &s.series[i].history
			if steps >= trendColumns {
				*history = [trendColumns]uint8{}
			} else {
				copy(history[:], history[steps:])
				clear(history[trendColumns-steps:])
			}
		}
		s.lastHistory = s.lastHistory.Add(time.Duration(steps) * time.Second)
	}
	for metric := trendMetric(0); metric < trendMetricCount; metric++ {
		series := &s.series[metric]
		if valid[metric] {
			series.value = values[metric]
			score := trendScore(metric, values[metric])
			if !series.valid || dt <= 0 {
				series.score = score
			} else {
				series.score += (score - series.score) * (1 - math.Exp(-dt))
			}
			series.history[trendColumns-1] = max(series.history[trendColumns-1], trendLevel(metric, values[metric]))
		} else {
			series.score = 0
		}
		series.valid = valid[metric]
	}

	if initial {
		// Warm-start busy slots without waiting on empty network baselines.
		for range s.slots {
			candidate, victim := s.replacement()
			if candidate == trendNone {
				break
			}
			s.slots[victim] = candidate
		}
	} else if now.Sub(s.lastEvaluation) >= time.Second {
		s.lastEvaluation = now
		s.choose(now)
	}
	return s.frame()
}

func (s *smartTrends) contains(metric trendMetric) bool {
	for _, current := range s.slots {
		if current == metric {
			return true
		}
	}
	return false
}

func (s *smartTrends) displayedScore(metric trendMetric) float64 {
	if !s.series[metric].valid {
		return -1
	}
	return s.series[metric].score
}

func (s *smartTrends) replacement() (trendMetric, int) {
	candidate := trendNone
	for metric := trendMetric(0); metric < trendMetricCount; metric++ {
		if s.series[metric].valid && !s.contains(metric) &&
			(candidate == trendNone || s.series[metric].score > s.series[candidate].score) {
			candidate = metric
		}
	}
	victim := 0
	for i := 1; i < len(s.slots); i++ {
		if s.displayedScore(s.slots[i]) < s.displayedScore(s.slots[victim]) {
			victim = i
		}
	}
	if candidate == trendNone || s.series[candidate].score < s.displayedScore(s.slots[victim])+trendSwitchMargin {
		return trendNone, victim
	}
	return candidate, victim
}

func (s *smartTrends) choose(now time.Time) {
	busiest := 0.0
	for _, series := range s.series {
		busiest = math.Max(busiest, series.score)
	}
	if busiest < trendIdleScore {
		s.candidate = trendNone
		defaults := defaultTrendSlots()
		for i, metric := range s.slots {
			isDefault := false
			for _, normal := range defaults {
				isDefault = isDefault || metric == normal
			}
			if isDefault || now.Sub(s.shownAt[i]) < trendMinimumHold {
				continue
			}
			for _, normal := range defaults {
				if !s.contains(normal) {
					s.slots[i], s.shownAt[i] = normal, now
					return
				}
			}
		}
		return
	}
	candidate, victim := s.replacement()
	if candidate == trendNone {
		s.candidate = trendNone
		return
	}
	if s.candidate != candidate {
		s.candidate, s.candidateSince = candidate, now
		return
	}
	if now.Sub(s.candidateSince) < trendCandidateHold {
		return
	}
	if s.series[s.slots[victim]].valid && now.Sub(s.shownAt[victim]) < trendMinimumHold {
		return
	}
	s.slots[victim], s.shownAt[victim] = candidate, now
	s.candidate = trendNone
}

func (s *smartTrends) frame() [4]smartTrend {
	var result [4]smartTrend
	for i, metric := range s.slots {
		result[i].metric = trendNone
		if s.connected && s.series[metric].valid {
			result[i] = smartTrend{metric: metric, value: s.series[metric].value, levels: s.series[metric].history}
		}
	}
	return result
}
