//go:build !linux || hosttest

package native

func panicPlatformNotSupported() {
	panic("platform not supported")
}

func setUpNativeHandlers() {
	panicPlatformNotSupported()
}

func videoInit(int32) error { panicPlatformNotSupported(); return nil }
func videoShutdown()        { panicPlatformNotSupported() }
func videoStart()           { panicPlatformNotSupported() }
func videoStop()            { panicPlatformNotSupported() }

func videoGetBitrateKbps() (int32, error) {
	panicPlatformNotSupported()
	return 0, nil
}

func videoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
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

func crash() {
	panicPlatformNotSupported()
}
