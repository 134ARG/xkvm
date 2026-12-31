package native

import "github.com/134ARG/xkvm/internal/videostream"

// NativeInterface is the application-facing video control surface.
type NativeInterface interface {
	Available() bool
	Retry() error
	VideoSetRateControl(videostream.Tuning) error
	ConfigureStream(tuning videostream.Tuning, codec int32, start bool) error
	VideoSetEDID(edid string) error
	VideoGetEDID() (string, error)
	VideoLogStatus() (string, error)
	VideoStop() error
	VideoRequestIDR() error
}
