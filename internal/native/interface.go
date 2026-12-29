package native

// NativeInterface defines the interface that both Native and NativeProxy implement
type NativeInterface interface {
	Start() error
	VideoSetSleepMode(enabled bool) error
	VideoGetSleepMode() (bool, error)
	VideoSleepModeSupported() bool
	VideoSetRateControl(factor float64, cbr bool, gop, maxReencode int32) error
	VideoGetQualityFactor() (float64, error)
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
