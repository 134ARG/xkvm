package videostream

import (
	"fmt"
	"strings"

	"github.com/pion/webrtc/v4"
)

const (
	Auto int32 = -1
	H264 int32 = 0
	H265 int32 = 1
)

// Choose from the offered video payloads, not platform or user-agent guesses.
func SelectCodec(offer *webrtc.SessionDescription, setting int32) (int32, error) {
	desc, err := offer.Unmarshal()
	if err != nil {
		return 0, err
	}
	first := Auto
	for _, media := range desc.MediaDescriptions {
		if media.MediaName.Media != "video" || media.MediaName.Port.Value == 0 {
			continue
		}
		formats := make(map[string]int32)
		for _, attr := range media.Attributes {
			if attr.Key != "rtpmap" {
				continue
			}
			fields := strings.Fields(attr.Value)
			if len(fields) != 2 {
				continue
			}
			switch strings.ToLower(fields[1]) {
			case "h264/90000":
				formats[fields[0]] = H264
			case "h265/90000":
				formats[fields[0]] = H265
			}
		}
		// Preference order is in the m= line, not the rtpmap attribute order.
		for _, pt := range media.MediaName.Formats {
			codec, ok := formats[pt]
			if !ok {
				continue
			}
			if setting == Auto || codec == setting {
				return codec, nil
			}
			if first == Auto {
				first = codec
			}
		}
		break
	}
	if first != Auto {
		return first, nil
	}
	return 0, fmt.Errorf("no compatible H.264/H.265 video codec in offer")
}
