package videostream

import (
	"bytes"
	"math"
	"slices"
	"sync"
	"time"
)

// Only scalar measurements survive the callback; the socket buffer is reused.
// Sorting and allocations happen on diagnostic requests, not the send path.
type Stats struct {
	mu          sync.Mutex
	samples     [120]sample
	next, count int
	generation  uint32
	updated     time.Time
	peak        float64
	lastIDR     int
	maxReencode int32
}

type sample struct {
	submitted, encoded, sent uint64
	queue, encode, ipc, send int64
	size, packets            int
	kind                     frameKind
}

type frameKind uint8

const (
	unknown frameKind = iota
	idr
	inter
)

// Rockit's normal IP stream is Annex B. Look for the first VCL NAL,
// not just the first byte (IDRs are often preceded by VPS/SPS/PPS/SEI).
// CRA, parameter-only or unrecognized access units stay in the overall stats.
func classify(codec int32, data []byte) frameKind {
	for len(data) > 0 {
		start := bytes.Index(data, []byte{0, 0, 1})
		if start < 0 || start+3 >= len(data) {
			break
		}
		data = data[start+3:]
		if codec == H264 {
			switch data[0] & 31 {
			case 5:
				return idr
			case 1:
				return inter
			}
		} else if codec == H265 && len(data) >= 2 {
			switch (data[0] >> 1) & 63 {
			case 19, 20:
				return idr
			case 0, 1:
				return inter
			}
		}
	}
	return unknown
}

func elapsed(start, end uint64) int64 {
	if start == 0 || end < start {
		return -1
	}
	return int64(end - start)
}

func (s *Stats) Observe(f Frame, readUS, sentUS uint64, packets int) {
	v := sample{
		submitted: f.SubmittedUS,
		encoded:   f.EncodedUS,
		sent:      sentUS,
		queue:     elapsed(f.CaptureUS, f.SubmittedUS),
		encode:    elapsed(f.SubmittedUS, f.EncodedUS),
		ipc:       elapsed(f.EncodedUS, readUS),
		send:      elapsed(readUS, sentUS),
		size:      len(f.Data),
		packets:   packets,
		kind:      classify(f.Codec, f.Data),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != f.Generation {
		s.generation = f.Generation
		s.next, s.count, s.lastIDR = 0, 0, 0
	}
	// Sender-side proxy for one WebRTC estimator input, not a delay estimate.
	// Like the receiver, keep its history across VENC changes within a session.
	s.peak = math.Max(s.peak*0.9999, float64(v.size))
	if v.kind == idr {
		s.lastIDR = v.size
	}
	s.maxReencode = f.MaxReencode
	s.samples[s.next] = v
	s.next = (s.next + 1) % len(s.samples)
	s.count = min(s.count+1, len(s.samples))
	s.updated = time.Now()
}

// Distribution uses the units of the containing field (ms, bytes or packets).
type Distribution struct {
	Mean  float64 `json:"mean"`
	P95   float64 `json:"p95"`
	Max   float64 `json:"max"`
	Count int     `json:"count"`
}

type Snapshot struct {
	MaxReencode    *int32        `json:"maxReencode,omitempty"`
	Frames         int           `json:"frames"`
	Queue          *Distribution `json:"queue,omitempty"`
	Encode         *Distribution `json:"encode,omitempty"`
	IPC            *Distribution `json:"ipc,omitempty"`
	Send           *Distribution `json:"send,omitempty"`
	InputInterval  *Distribution `json:"inputInterval,omitempty"`
	OutputInterval *Distribution `json:"outputInterval,omitempty"`
	SendInterval   *Distribution `json:"sendInterval,omitempty"`
	Packets        *Distribution `json:"packets"`
	Bytes          *Distribution `json:"bytes"`
	IDR            *Distribution `json:"idr,omitempty"`
	Inter          *Distribution `json:"inter,omitempty"`
	LastIDRBytes   int           `json:"lastIdrBytes,omitempty"`
	PeakBytes      float64       `json:"peakBytes"`
	Kbps           float64       `json:"kbps,omitempty"`
}

func summarize(values []int64, scale float64) *Distribution {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	var sum int64
	for _, v := range values {
		sum += v
	}
	return &Distribution{
		Mean:  float64(sum) / float64(len(values)) / scale,
		P95:   float64(values[(95*len(values)-1)/100]) / scale,
		Max:   float64(values[len(values)-1]) / scale,
		Count: len(values),
	}
}

func (s *Stats) Snapshot() *Snapshot {
	s.mu.Lock()
	if s.count == 0 || time.Since(s.updated) > time.Second {
		s.mu.Unlock()
		return nil
	}
	// Copy in presentation order, including after the ring wraps.
	window := make([]sample, s.count)
	n := copy(window, s.samples[(s.next+len(s.samples)-s.count)%len(s.samples):])
	copy(window[n:], s.samples[:s.count-n])
	result := Snapshot{Frames: s.count, PeakBytes: s.peak, LastIDRBytes: s.lastIDR}
	if limit := s.maxReencode; limit >= 0 {
		result.MaxReencode = &limit
	}
	s.mu.Unlock()

	var encodedBytes int64
	var queue, encode, ipc, send, inputs, outputs, sends, packets, sizes, keys, delta []int64
	add := func(dst *[]int64, value int64) {
		if value >= 0 {
			*dst = append(*dst, value)
		}
	}
	for i, v := range window {
		add(&queue, v.queue)
		add(&encode, v.encode)
		add(&ipc, v.ipc)
		add(&send, v.send)
		size := int64(v.size)
		sizes = append(sizes, size)
		packets = append(packets, int64(v.packets))
		switch v.kind {
		case idr:
			keys = append(keys, size)
		case inter:
			delta = append(delta, size)
		}
		if i > 0 {
			prev := window[i-1]
			add(&inputs, elapsed(prev.submitted, v.submitted))
			add(&outputs, elapsed(prev.encoded, v.encoded))
			add(&sends, elapsed(prev.sent, v.sent))
			encodedBytes += size
		}
	}
	if us := elapsed(window[0].encoded, window[len(window)-1].encoded); us > 0 {
		// Bytes emitted in (first, last], excluding the first frame.
		result.Kbps = float64(encodedBytes) * 8000 / float64(us)
	}
	result.Queue = summarize(queue, 1000)
	result.Encode = summarize(encode, 1000)
	result.IPC = summarize(ipc, 1000)
	result.Send = summarize(send, 1000)
	result.InputInterval = summarize(inputs, 1000)
	result.OutputInterval = summarize(outputs, 1000)
	result.SendInterval = summarize(sends, 1000)
	result.Packets = summarize(packets, 1)
	result.Bytes = summarize(sizes, 1)
	result.IDR = summarize(keys, 1)
	result.Inter = summarize(delta, 1)
	return &result
}
