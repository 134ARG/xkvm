package native

type EmptyNativeInterface struct {
}

func (e *EmptyNativeInterface) Start() error { return nil }

func (e *EmptyNativeInterface) VideoSetSleepMode(enabled bool) error { return nil }

func (e *EmptyNativeInterface) VideoGetSleepMode() (bool, error) { return false, nil }

func (e *EmptyNativeInterface) VideoSleepModeSupported() bool {
	return false
}

func (e *EmptyNativeInterface) VideoSetRateControl(factor float64, cbr bool, gop, maxReencode int32) error {
	return nil
}

func (e *EmptyNativeInterface) VideoGetQualityFactor() (float64, error) {
	return 0, nil
}

func (e *EmptyNativeInterface) VideoSetEncoder(encoder int32) error {
	return nil
}

func (e *EmptyNativeInterface) VideoGetEncoder() (int32, error) {
	return 0, nil
}

func (e *EmptyNativeInterface) VideoSetEDID(edid string) error {
	return nil
}

func (e *EmptyNativeInterface) VideoGetEDID() (string, error) {
	return "", nil
}

func (e *EmptyNativeInterface) VideoLogStatus() (string, error) {
	return "", nil
}

func (e *EmptyNativeInterface) VideoStop() error {
	return nil
}

func (e *EmptyNativeInterface) VideoStart() error {
	return nil
}

func (e *EmptyNativeInterface) DoNotUseThisIsForCrashTestingOnly() {}

func (e *EmptyNativeInterface) VideoRequestIDR() error { return nil }
