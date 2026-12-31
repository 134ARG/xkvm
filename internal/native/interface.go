package native

// NativeInterface is the application-facing video control surface.
type NativeInterface interface {
	VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error
	VideoSetEncoder(encoder int32) error
	VideoSetEDID(edid string) error
	VideoGetEDID() (string, error)
	VideoLogStatus() (string, error)
	VideoStop() error
	VideoStart() error
	VideoRequestIDR() error
}
