package native

// DefaultEDID is the default EDID for the video stream.
const DefaultEDID = "00ffffffffffff0052620188008888881c150103800000780a0dc9a05747982712484c00000001010101010101010101010101010101023a801871382d40582c4500c48e2100001e011d007251d01e206e285500c48e2100001e000000fc00543734392d6648443732300a20000000fd00147801ff1d000a202020202020017b"

// VideoState is the state of the video stream.
type VideoState struct {
	Ready          bool                 `json:"ready"`
	Streaming      VideoStreamingStatus `json:"streaming"`
	Error          string               `json:"error,omitempty"` //no_signal, no_lock, out_of_range
	Width          int                  `json:"width"`
	Height         int                  `json:"height"`
	FramePerSecond float64              `json:"fps"`
}

// VideoSetRateControl updates all VENC rate parameters with at most one restart.
func (n *Native) VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoSetRateControl(bitrateKbps, cbr, gop, maxReencode)
}

// VideoGetBitrateKbps gets the bitrate in kbps.
func (n *Native) VideoGetBitrateKbps() (int32, error) {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoGetBitrateKbps()
}

// VideoSetEDID sets the EDID for the video stream.
func (n *Native) VideoSetEDID(edid string) error {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	if edid == "" {
		edid = DefaultEDID
	}

	return videoSetEDID(edid)
}

// VideoGetEDID gets the EDID for the video stream.
func (n *Native) VideoGetEDID() (string, error) {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoGetEDID()
}

// VideoLogStatus gets the log status for the video stream.
func (n *Native) VideoLogStatus() (string, error) {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoLogStatus(), nil
}

// VideoSetEncoder sets the encoder type for the video stream.
func (n *Native) VideoSetEncoder(encoder int32) error {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoSetEncoder(encoder)
}

// VideoGetEncoder gets the encoder type for the video stream.
func (n *Native) VideoGetEncoder() (int32, error) {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	return videoGetEncoder()
}

// VideoStop stops the video stream.
func (n *Native) VideoStop() error {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	videoStop()
	return nil
}

// VideoStart starts the video stream.
func (n *Native) VideoStart() error {
	n.videoLock.Lock()
	defer n.videoLock.Unlock()

	videoStart()
	return nil
}

func (n *Native) VideoRequestIDR() error {
	videoRequestIDR()
	return nil
}
