package native

// NativeInterface defines the interface that both Native and NativeProxy implement
type NativeInterface interface {
	Start() error
	VideoSetSleepMode(enabled bool) error
	VideoGetSleepMode() (bool, error)
	VideoSleepModeSupported() bool
	VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error
	VideoGetBitrateKbps() (int32, error)
	VideoSetEncoder(encoder int32) error
	VideoGetEncoder() (int32, error)
	VideoSetEDID(edid string) error
	VideoGetEDID() (string, error)
	VideoLogStatus() (string, error)
	VideoStop() error
	VideoStart() error
	VideoRequestIDR() error
	DoNotUseThisIsForCrashTestingOnly()
}
