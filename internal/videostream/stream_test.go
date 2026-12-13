package videostream

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
	"testing/iotest"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestFrameProtocol(t *testing.T) {
	f := Frame{Data: []byte{1, 2, 3}, CaptureUS: 1 << 48, SubmittedUS: 1<<48 + 200, EncodedUS: 1<<48 + 8000, Generation: 12, Codec: H265, MaxReencode: -1}
	var wire bytes.Buffer
	if err := WriteFrame(&wire, f); err != nil {
		t.Fatal(err)
	}
	b := wire.Bytes()
	buf := make([]byte, 4)
	for _, invalid := range [][]byte{nil, b[:headerSize-1], b[:len(b)-1], make([]byte, headerSize), bytes.Repeat([]byte{255}, headerSize)} {
		if _, err := ReadFrame(bytes.NewReader(invalid), buf); err == nil {
			t.Fatal("accepted malformed frame")
		}
	}
	got, err := ReadFrame(iotest.OneByteReader(&wire), buf)
	if err != nil || !reflect.DeepEqual(got, f) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := ReadFrame(&wire, buf); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

type recorder []rtp.Header

func (r *recorder) WriteRTP(p *rtp.Packet) error { *r = append(*r, p.Header); return nil }

func TestCaptureTimeline(t *testing.T) {
	for _, codec := range []int32{H264, H265} {
		var packets recorder
		sender := NewSender(codec, &packets)
		data := []byte{0, 0, 0, 1, 0x65, 1}
		if codec == H265 {
			data[4] = 0x26
		}
		f := Frame{Data: append(data, bytes.Repeat([]byte{7}, 3000)...), Codec: codec, Generation: 1}
		// The socket may have been idle for hours. Encode and IPC jitter must
		// not shift the timestamp of either this access unit or the next one.
		var first uint32
		for i, stamp := range []uint64{50_000_000_000, 50_000_016_667, 50_000_033_334, 50_000_066_667, 60_000_000_000, 60_000_016_667, 60_000_050_000} {
			f.CaptureUS = stamp
			f.SubmittedUS = stamp + uint64(i*123)
			f.EncodedUS = stamp + uint64(30000-i*888)
			if i == 6 {
				f.Generation++
			}
			start := len(packets)
			if _, err := sender.Write(f, 0); err != nil {
				t.Fatal(err)
			}
			if len(packets)-start < 2 {
				t.Fatal("expected fragmented access unit")
			}
			if i == 0 {
				first = packets[0].Timestamp
			}
			want := []uint32{0, 1500, 3000, 6000, 7500, 9000, 10500}[i]
			for j, h := range packets[start:] {
				if h.Timestamp-first != want || h.Marker != (j == len(packets)-start-1) {
					t.Fatalf("codec %d frame %d packet %d offset %d, marker %v", codec, i, j, h.Timestamp-first, h.Marker)
				}
				if k := start + j; k > 0 && h.SequenceNumber != packets[k-1].SequenceNumber+1 {
					t.Fatal("non-contiguous sequence")
				}
			}
		}
		f.Codec = 1 - codec
		if _, err := sender.Write(f, 0); !errors.Is(err, ErrCodecMismatch) {
			t.Fatal("forwarded old codec")
		}
	}
}

func TestTimestampFallbackAndRollover(t *testing.T) {
	c := timeline{ticks: ^uint32(0) - 899}
	c.stamp(Frame{SubmittedUS: 5000000})
	if got := c.stamp(Frame{SubmittedUS: 5010000}); got != 0 {
		t.Fatalf("wrap: %d", got)
	}
	if got := c.stamp(Frame{SubmittedUS: 10}); got != 1500 {
		t.Fatalf("regression: %d", got)
	}
	if got := c.stamp(Frame{EncodedUS: 20010}); got != 3300 {
		t.Fatalf("fallback: %d", got)
	}
}

func TestFeedback(t *testing.T) {
	var s Sender
	now := time.Now()
	nack := &rtcp.TransportLayerNack{}
	pli := &rtcp.PictureLossIndication{}
	fir := &rtcp.FullIntraRequest{}
	if s.ShouldRequestIDR([]rtcp.Packet{nack}, now) ||
		!s.ShouldRequestIDR([]rtcp.Packet{nack, pli, fir}, now) ||
		s.ShouldRequestIDR([]rtcp.Packet{pli}, now.Add(time.Millisecond)) ||
		!s.ShouldRequestIDR([]rtcp.Packet{fir}, now.Add(250*time.Millisecond)) {
		t.Fatal("unexpected IDR feedback")
	}
}

func TestStats(t *testing.T) {
	var s Stats
	if s.Snapshot() != nil {
		t.Fatal("stale stats")
	}
	for i := 0; i <= 120; i++ {
		s.Observe(Frame{SubmittedUS: 10, EncodedUS: 10 + uint64(i)*1000}, 130010, 130510, 1)
	}
	v := s.Snapshot()
	if v.MaxReencode == nil || *v.MaxReencode != 0 || v.Frames != 120 || v.Queue != nil || v.Encode.Mean != 60.5 || v.Encode.P95 != 114 || v.Send.Mean != 0.5 || v.IPC.Mean != 69.5 {
		t.Fatalf("wrong window %+v %+v", v, v.Encode)
	}
	s.Observe(Frame{CaptureUS: 1, SubmittedUS: 1001, Generation: 2, MaxReencode: -1}, 0, 0, 1)
	if v := s.Snapshot(); v.MaxReencode != nil || v.Frames != 1 || v.Queue.Mean != 1 || v.Encode != nil {
		t.Fatalf("new stream %+v", v)
	}
	s.updated = time.Now().Add(-2 * time.Second)
	if s.Snapshot() != nil {
		t.Fatal("stale stats")
	}
}

func TestSelectCodec(t *testing.T) {
	const header = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96 97\r\n"
	const avc = "a=rtpmap:96 H264/90000\r\n"
	const hevc = "a=rtpmap:97 h265/90000\r\n"
	for _, tc := range []struct {
		attrs         string
		setting, want int32
	}{
		{avc + hevc, H264, H264},
		{avc + hevc, H265, H265},
		{avc, H265, H264},
		{avc + hevc, Auto, H264},
		{hevc + avc, Auto, H264},
		{hevc, H264, H265},
		{avc + "a=rtpmap:98 H265/90000\r\n", Auto, H264},
		{"", Auto, -1},
	} {
		sd := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: header + tc.attrs}
		got, err := SelectCodec(&sd, tc.setting)
		if (tc.want < 0) != (err != nil) || (err == nil && got != tc.want) {
			t.Errorf("%+v: %v, %v", tc, got, err)
		}
	}
}
