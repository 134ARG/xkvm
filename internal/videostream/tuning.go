package videostream

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// Tuning is one atomic set of video settings. The bitrate is the VBR cap
// (nominal rate = cap/2) or the CBR target, in kbps.
type Tuning struct {
	VideoCodec         int32   `json:"video_codec"`
	PerformanceMode    bool    `json:"video_performance_mode"`
	MaxReencode        int32   `json:"video_max_reencode"`
	VideoQualityFactor float64 `json:"video_quality_factor"`
	RateControl        string  `json:"video_rate_control"`
	GOP                int32   `json:"video_gop"`
	PacingMS           int     `json:"video_pacing_ms"`
	PlayoutMaxMS       *int    `json:"video_playout_max_ms"` // nil: no hint. Zero is an explicit request.
}

func DefaultTuning() Tuning {
	return Tuning{
		VideoCodec:         Auto,
		PerformanceMode:    true,
		MaxReencode:        0,
		VideoQualityFactor: 5000,
		RateControl:        "vbr",
		GOP:                30,
		PlayoutMaxMS:       new(int), // Request 0 ms only when negotiated; explicit JSON null stays Auto.
	}
}

func (v Tuning) Validate() error {
	if v.VideoCodec < Auto || v.VideoCodec > H265 {
		return fmt.Errorf("invalid video codec: %d", v.VideoCodec)
	}
	if v.MaxReencode < 0 || v.MaxReencode > 3 {
		return fmt.Errorf("invalid max re-encode count: %d", v.MaxReencode)
	}
	if v.VideoQualityFactor < 1000 || v.VideoQualityFactor > 20000 || math.Trunc(v.VideoQualityFactor) != v.VideoQualityFactor {
		return fmt.Errorf("invalid bitrate: %v kbps", v.VideoQualityFactor)
	}
	if v.RateControl != "vbr" && v.RateControl != "cbr" {
		return fmt.Errorf("invalid rate control: %q", v.RateControl)
	}
	switch v.GOP {
	case 30, 60, 120, 300:
	default:
		return fmt.Errorf("invalid GOP: %d", v.GOP)
	}
	switch v.PacingMS {
	case 0, 2, 4, 8:
	default:
		return fmt.Errorf("invalid RTP pacing window: %d ms", v.PacingMS)
	}
	if v.PlayoutMaxMS != nil {
		switch *v.PlayoutMaxMS {
		case 0, 10, 20, 50:
		default:
			return fmt.Errorf("invalid playout delay: %d ms", *v.PlayoutMaxMS)
		}
	}
	return nil
}

const PlayoutURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

type Playout struct {
	Offered bool  `json:"offered"`
	ID      uint8 `json:"id,omitempty"`
}

// Register only the additional send capability. NewAPI keeps its default
// NACK, RTCP reporting and other interceptors.
func MediaEngine() (*webrtc.MediaEngine, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	return m, m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: PlayoutURI}, webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverDirectionSendonly)
}

func playoutID(sd *webrtc.SessionDescription, direction string) (bool, uint8) {
	if sd == nil {
		return false, 0
	}
	desc, err := sd.Unmarshal()
	if err != nil {
		return false, 0
	}
	for _, m := range desc.MediaDescriptions {
		if m.MediaName.Media != "video" || m.MediaName.Port.Value == 0 {
			continue
		}
		for _, a := range m.Attributes {
			if a.Key != "extmap" {
				continue
			}
			fields := strings.Fields(a.Value)
			if len(fields) < 2 || fields[1] != PlayoutURI {
				continue
			}
			n, dir, _ := strings.Cut(fields[0], "/")
			if dir != "" && dir != "sendrecv" && dir != direction {
				return true, 0
			}
			id, err := strconv.ParseUint(n, 10, 8)
			if err != nil {
				return true, 0
			}
			return true, uint8(id)
		}
		break
	}
	return false, 0
}

// Never put an unnegotiated extension, or an audio-only mapping, on video.
func NegotiatedPlayout(offer, answer *webrtc.SessionDescription) Playout {
	offered, inID := playoutID(offer, "recvonly")
	_, outID := playoutID(answer, "sendonly")
	if inID != outID {
		outID = 0
	}
	return Playout{Offered: offered, ID: outID}
}

// Configure applies only the transport settings. Changing them never
// restarts VENC, resets RTP sequence numbers or queues another frame.
func (s *Sender) Configure(v Tuning, ext Playout) error {
	if err := v.Validate(); err != nil {
		return err
	}
	var payload []byte
	if ext.ID != 0 && v.PlayoutMaxMS != nil {
		var err error
		payload, err = (rtp.PlayoutDelayExtension{MaxDelay: uint16(*v.PlayoutMaxMS / 10)}).Marshal()
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playoutID = ext.ID
	s.playout = payload
	s.payload.extensionBytes = 0
	if payload != nil {
		s.payload.extensionBytes = 8
		if ext.ID > 14 {
			s.payload.extensionBytes = 12
		}
	}
	s.pacingMS = v.PacingMS
	return nil
}

// Spread bursts in at most one group per ms. Four or fewer packets are
// always immediate. Each deadline is absolute: a late wakeup can't compound.
func pacingOffset(index, total, windowMS int) time.Duration {
	groups := min((total+3)/4, windowMS+1)
	return time.Duration(index*groups/total) * time.Millisecond
}
