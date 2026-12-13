package videostream

import (
	"errors"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

type RTPWriter interface{ WriteRTP(*rtp.Packet) error }

// Sender owns one timeline and one packet sequence per WebRTC track.
type Sender struct {
	mu         sync.Mutex
	codec      int32
	packetizer rtp.Packetizer
	writer     RTPWriter
	clock      timeline
	lastIDR    time.Time
}

func NewSender(codec int32, writer RTPWriter) *Sender {
	var payload rtp.Payloader = &codecs.H264Payloader{}
	if codec == H265 {
		payload = &codecs.H265Payloader{}
	}
	// Match Pion's sample track MTU. TrackLocalStaticRTP fills in negotiated SSRC/PT.
	return &Sender{
		codec:      codec,
		writer:     writer,
		packetizer: rtp.NewPacketizerWithOptions(1200, payload, rtp.NewRandomSequencer(), 90000),
	}
}

type timeline struct {
	lastUS     uint64
	generation uint32
	ticks      uint32
	remainder  uint64
}

func (c *timeline) stamp(f Frame) uint32 {
	pts := f.CaptureUS
	if pts == 0 {
		pts = f.SubmittedUS
	}
	if pts == 0 {
		pts = f.EncodedUS
	}
	if c.lastUS != 0 {
		// Restart, broken PTS or prolonged loss of signal: rebase without
		// projecting time spent offline onto the next frame.
		if f.Generation != c.generation || pts <= c.lastUS || pts-c.lastUS > 1_000_000 {
			c.ticks += 1500 // one nominal frame at 60 Hz
			c.remainder = 0
		} else {
			n := (pts-c.lastUS)*90 + c.remainder
			c.ticks += uint32(n / 1000)
			c.remainder = n % 1000
		}
	}
	c.lastUS = pts
	c.generation = f.Generation
	return c.ticks
}

var ErrCodecMismatch = errors.New("frame does not match negotiated codec")

func (s *Sender) Write(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Codec != s.codec {
		return ErrCodecMismatch
	}
	// Packetize with zero advance to retain Pion's random initial timestamp.
	// Apply the current frame's capture offset to every fragment, not the next frame.
	offset := s.clock.stamp(f)
	for _, pkt := range s.packetizer.Packetize(f.Data, 0) {
		pkt.Timestamp += offset
		if err := s.writer.WriteRTP(pkt); err != nil {
			return err
		}
	}
	return nil
}

// ShouldRequestIDR coalesces compound and repeated feedback. Called only
// by the session's RTCP reader. NACK retransmission stays with Pion.
func (s *Sender) ShouldRequestIDR(packets []rtcp.Packet, now time.Time) bool {
	if now.Sub(s.lastIDR) < 250*time.Millisecond {
		return false
	}
	for _, p := range packets {
		switch p.(type) {
		case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
			s.lastIDR = now
			return true
		}
	}
	return false
}
