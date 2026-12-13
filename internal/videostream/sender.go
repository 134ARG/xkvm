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
	payload    *videoPayload
	writer     RTPWriter
	clock      timeline
	lastIDR    time.Time
	pacingMS   int
	playoutID  uint8
	playout    []byte
}

// Preserve the baseline packet size when no playout hint is sent. Changing
// the payload budget must not recreate the packetizer (sequence, clock, SPS).
type videoPayload struct {
	rtp.Payloader
	extensionBytes uint16
}

func (v *videoPayload) Payload(mtu uint16, data []byte) [][]byte {
	return v.Payloader.Payload(mtu-v.extensionBytes, data)
}

func NewSender(codec int32, writer RTPWriter) *Sender {
	var payload rtp.Payloader = &codecs.H264Payloader{}
	if codec == H265 {
		payload = &codecs.H265Payloader{}
	}
	p := &videoPayload{Payloader: payload}
	// TrackLocalStaticRTP fills in negotiated SSRC/PT.
	return &Sender{
		codec:      codec,
		payload:    p,
		writer:     writer,
		packetizer: rtp.NewPacketizerWithOptions(1200, p, rtp.NewRandomSequencer(), 90000),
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

func (s *Sender) Write(f Frame, readUS uint64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Codec != s.codec {
		return 0, ErrCodecMismatch
	}
	// Charge IPC and packetization to the pacing budget rather than
	// sleeping for another full window when the sender is already behind.
	var start time.Time
	if s.pacingMS > 0 {
		age := max(int64(0), elapsed(f.EncodedUS, readUS))
		if age < int64(s.pacingMS)*1000 {
			start = time.Now().Add(-time.Duration(age) * time.Microsecond)
		}
	}
	// Apply the current frame's capture offset to every fragment.
	offset := s.clock.stamp(f)
	packets := s.packetizer.Packetize(f.Data, 0)
	var lastOffset time.Duration
	for i, pkt := range packets {
		pkt.Timestamp += offset
		if s.playout != nil {
			if s.playoutID > 14 {
				pkt.Extension = true
				pkt.ExtensionProfile = rtp.ExtensionProfileTwoByte
			}
			if err := pkt.SetExtension(s.playoutID, s.playout); err != nil {
				return i, err
			}
		}
		if !start.IsZero() {
			if due := pacingOffset(i, len(packets), s.pacingMS); due > lastOffset {
				time.Sleep(time.Until(start.Add(due)))
				lastOffset = due
			}
		}
		if err := s.writer.WriteRTP(pkt); err != nil {
			return i, err
		}
	}
	return len(packets), nil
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
