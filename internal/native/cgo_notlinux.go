//go:build !linux

package native

func panicPlatformNotSupported() {
	panic("platform not supported")
}

func setUpNativeHandlers() {
	panicPlatformNotSupported()
}

func videoGetStreamQualityFactor() (float64, error) {
	panicPlatformNotSupported()
	return 0, nil
}

func videoSetRateControl(factor float64, cbr bool, gop, maxReencode int32) error {
	panicPlatformNotSupported()
	return nil
}

func videoLogStatus() string {
	panicPlatformNotSupported()
	return ""
}

func videoGetEDID() (string, error) {
	panicPlatformNotSupported()
	return "", nil
}

func videoSetEDID(edid string) error {
	panicPlatformNotSupported()
	return nil
}

func videoGetEncoder() (int32, error) {
	panicPlatformNotSupported()
	return 0, nil
}

func videoRequestIDR() { panicPlatformNotSupported() }

func videoSetEncoder(encoder int32) error {
	panicPlatformNotSupported()
	return nil
}

func videoGetStreamingStatus() VideoStreamingStatus {
	panicPlatformNotSupported()
	return VideoStreamingStatusInactive
}

func crash() {
	panicPlatformNotSupported()
}
