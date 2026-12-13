package videostream

import (
	"slices"
	"sync"
	"time"
)

// Stats keeps a bounded window. Sorting and allocations happen only on
// a diagnostic request, never while sending a frame.
type Stats struct {
	mu          sync.Mutex
	samples     [120]sample
	next, count int
	generation  uint32
	updated     time.Time
}

type sample struct{ queue, encode, ipc, send int64 }

func elapsed(start, end uint64) int64 {
	if start == 0 || end < start {
		return -1
	}
	return int64(end - start)
}

func (s *Stats) Observe(f Frame, readUS, sentUS uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != f.Generation {
		s.generation = f.Generation
		s.next, s.count = 0, 0
	}
	s.samples[s.next] = sample{
		queue:  elapsed(f.CaptureUS, f.SubmittedUS),
		encode: elapsed(f.SubmittedUS, f.EncodedUS),
		ipc:    elapsed(f.EncodedUS, readUS),
		send:   elapsed(readUS, sentUS),
	}
	s.next = (s.next + 1) % len(s.samples)
	s.count = min(s.count+1, len(s.samples))
	s.updated = time.Now()
}

type Timing struct {
	Mean float64 `json:"mean"`
	P95  float64 `json:"p95"`
}

type Snapshot struct {
	Frames int     `json:"frames"`
	Queue  *Timing `json:"queue,omitempty"`
	Encode *Timing `json:"encode,omitempty"`
	IPC    *Timing `json:"ipc,omitempty"`
	Send   *Timing `json:"send,omitempty"`
}

func summarize(values []int64) *Timing {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	var sum int64
	for _, v := range values {
		sum += v
	}
	return &Timing{float64(sum) / float64(len(values)) / 1000, float64(values[(95*len(values)-1)/100]) / 1000}
}

func (s *Stats) Snapshot() *Snapshot {
	s.mu.Lock()
	if s.count == 0 || time.Since(s.updated) > time.Second {
		s.mu.Unlock()
		return nil
	}
	window := s.samples
	count := s.count
	s.mu.Unlock()
	var columns [4][]int64
	for _, v := range window[:count] {
		for i, d := range [...]int64{v.queue, v.encode, v.ipc, v.send} {
			if d >= 0 {
				columns[i] = append(columns[i], d)
			}
		}
	}
	return &Snapshot{
		Frames: count,
		Queue:  summarize(columns[0]),
		Encode: summarize(columns[1]),
		IPC:    summarize(columns[2]),
		Send:   summarize(columns[3]),
	}
}
