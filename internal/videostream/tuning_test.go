package videostream

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestTuning(t *testing.T) {
	var c = DefaultTuning()
	if err := json.Unmarshal([]byte(`{"video_quality_factor":6000}`), &c); err != nil {
		t.Fatal(err)
	}
	if !c.PerformanceMode || c.MaxReencode != 0 || c.VideoCodec != Auto {
		t.Fatalf("bad hardware defaults: %+v", c)
	}
	if c.Validate() != nil || c.GOP != 30 || c.RateControl != "vbr" || c.PacingMS != 0 || c.PlayoutMaxMS == nil || *c.PlayoutMaxMS != 0 || c.VideoQualityFactor != 6000 {
		t.Fatal(c)
	}
	for _, bad := range []func(*Tuning){
		func(v *Tuning) { v.VideoCodec = 2 },
		func(v *Tuning) { v.MaxReencode = -1 }, func(v *Tuning) { v.MaxReencode = 4 },
		func(v *Tuning) { v.GOP = 0 }, func(v *Tuning) { v.GOP = 31 }, func(v *Tuning) { v.RateControl = "auto" },
		func(v *Tuning) { v.VideoQualityFactor = math.NaN() }, func(v *Tuning) { v.VideoQualityFactor = 20001 },
		func(v *Tuning) { v.PacingMS = 99 }, func(v *Tuning) { ms := 25; v.PlayoutMaxMS = &ms },
	} {
		v := c
		bad(&v)
		if v.Validate() == nil {
			t.Errorf("accepted invalid settings: %+v", v)
		}
	}
}

func TestPacketPacing(t *testing.T) {
	for _, ms := range []int{0, 2, 4, 8} {
		for n := 1; n <= 500; n++ {
			previous := time.Duration(0)
			for i := 0; i < n; i++ {
				d := pacingOffset(i, n, ms)
				if d < previous || d > time.Duration(ms)*time.Millisecond || ((i == 0 || n <= 4) && d != 0) {
					t.Fatalf("offset %v at packet %d/%d; budget %d", d, i, n, ms)
				}
				previous = d
			}
			if n > 36 && previous != time.Duration(ms)*time.Millisecond {
				t.Fatal("did not spread large burst")
			}
		}
	}
}

func TestPlayoutDirection(t *testing.T) {
	sd := func(media, id string) *webrtc.SessionDescription {
		return &webrtc.SessionDescription{SDP: "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=" + media + " 9 UDP/TLS/RTP/SAVPF 96\r\na=extmap:" + id + " " + PlayoutURI + "\r\n"}
	}
	for _, tc := range []struct {
		media, in, out string
		want           Playout
	}{
		{"audio", "3", "3", Playout{}},
		{"video", "3/recvonly", "3/sendonly", Playout{true, 3}},
		{"video", "3/sendonly", "3", Playout{true, 0}},
		{"video", "3", "4", Playout{true, 0}},
		{"video", "3", "3/recvonly", Playout{true, 0}},
		{"video", "16", "16", Playout{true, 16}},
	} {
		got := NegotiatedPlayout(sd(tc.media, tc.in), sd("video", tc.out))
		if got != tc.want {
			t.Fatalf("got %+v for %+v", got, tc)
		}
	}
}

type wireRecorder [][]byte

func (r *wireRecorder) WriteRTP(pkt *rtp.Packet) error {
	b, err := pkt.Marshal()
	*r = append(*r, b)
	return err
}

func TestPlayoutPackets(t *testing.T) {
	for _, id := range []uint8{0, 6, 18} {
		var wire wireRecorder
		s := NewSender(H264, &wire)
		v := DefaultTuning()
		data := append([]byte{0, 0, 1, 0x65}, bytes.Repeat([]byte{3}, 3000)...)
		var last uint16
		for i, ms := range []int{-1, 0, 20, -1} {
			v.PlayoutMaxMS = nil
			if ms >= 0 {
				v.PlayoutMaxMS = &ms
			}
			if err := s.Configure(v, Playout{ID: id, Offered: id > 0}); err != nil {
				t.Fatal(err)
			}
			before := len(wire)
			n, err := s.Write(Frame{Data: data, SubmittedUS: uint64(1000000 + i*16667)}, 0)
			if err != nil || n != len(wire)-before || n < 2 {
				t.Fatal(n, err)
			}
			for j, b := range wire[before:] {
				var p rtp.Packet
				if err := p.Unmarshal(b); err != nil {
					t.Fatal(err)
				}
				if len(b) > 1200 || (before+j > 0 && p.SequenceNumber != last+1) {
					t.Fatal("MTU or sequence discontinuity")
				}
				last = p.SequenceNumber
				if ms < 0 || id == 0 {
					if p.Extension {
						t.Fatal("unexpected extension")
					}
					continue
				}
				var ext rtp.PlayoutDelayExtension
				if err := ext.Unmarshal(p.GetExtension(id)); err != nil || ext.MinDelay != 0 || int(ext.MaxDelay)*10 != ms {
					t.Fatalf("wrong playout delay: %+v %v", ext, err)
				}
			}
		}
	}
}

func TestStreamProfile(t *testing.T) {
	for _, codec := range []int32{H264, H265} {
		peak := []byte{0, 0, 0, 1, 0x67, 1, 0, 0, 1, 0x65, 1}
		predicted := []byte{0, 0, 1, 0x41, 1}
		if codec == H265 {
			peak[4] = 0x40
			peak[9] = 0x28
			predicted[3] = 0x02
		}
		s := Stats{}
		for i := 0; i <= 120; i++ {
			frame := Frame{Data: predicted, Codec: codec, Generation: 1, SubmittedUS: uint64(i+1) * 10000}
			if i == 0 || i == 1 {
				frame.Data = peak
			}
			frame.EncodedUS = frame.SubmittedUS + 2000
			s.Observe(frame, frame.EncodedUS+300, frame.EncodedUS+700, 2)
		}
		v := s.Snapshot()
		if v.Frames != 120 || v.Kbps != 4 || v.IDR.Count != 1 || v.Inter.Count != 119 || v.Bytes.Max != 11 || v.Bytes.P95 != 5 || v.Packets.Mean != 2 || v.InputInterval.Mean != 10 || v.OutputInterval.P95 != 10 || v.SendInterval.Max != 10 {
			t.Fatalf("bad rolling window: %+v", v)
		}
		if math.Abs(v.PeakBytes-11*math.Pow(0.9999, 119)) > 1e-9 {
			t.Fatal(v.PeakBytes)
		}
		s.Observe(Frame{Data: predicted, Codec: codec, Generation: 1}, 0, 0, 1)
		if v = s.Snapshot(); v.IDR != nil || v.LastIDRBytes != 11 {
			t.Fatal("long GOP lost last IDR")
		}
		s.Observe(Frame{Data: predicted, Codec: codec, Generation: 2}, 0, 0, 1)
		if v = s.Snapshot(); v.Frames != 1 || v.LastIDRBytes != 0 || v.PeakBytes <= 5 || v.SendInterval != nil {
			t.Fatal("encoder reset incorrectly cleared peer history or retained old samples")
		}
	}
}

func TestDefaultPlayout(t *testing.T) {
	for _, tc := range []struct {
		input string
		id    uint8
		want  int
	}{
		{`{}`, 5, 0},
		{`{}`, 0, -1},
		{`{"video_playout_max_ms":null}`, 5, -1},
		{`{"video_playout_max_ms":20}`, 5, 20},
		{`{"video_playout_max_ms":0}`, 5, 0},
	} {
		v := DefaultTuning()
		if err := json.Unmarshal([]byte(tc.input), &v); err != nil {
			t.Fatal(err)
		}
		var wire wireRecorder
		s := NewSender(H265, &wire)
		if err := s.Configure(v, Playout{Offered: tc.id != 0, ID: tc.id}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Write(Frame{Codec: H265, Data: []byte{0, 0, 0, 1, 0x26, 1, 2, 3}}, 0); err != nil {
			t.Fatal(err)
		}
		var pkt rtp.Packet
		if err := pkt.Unmarshal(wire[0]); err != nil {
			t.Fatal(err)
		}
		if tc.want < 0 {
			if pkt.Extension {
				t.Errorf("unexpected extension: %+v", tc)
			}
			continue
		}
		var hint rtp.PlayoutDelayExtension
		if err := hint.Unmarshal(pkt.GetExtension(tc.id)); err != nil || hint.MinDelay != 0 || int(hint.MaxDelay)*10 != tc.want {
			t.Errorf("%+v: %+v, %v", tc, hint, err)
		}
	}
}
