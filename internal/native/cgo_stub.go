//go:build !linux || hosttest

package native

import "errors"

// Non-board builds can run the application without loading the Rockchip SDK.
var errNoVideo = errors.New("native video is unavailable on this platform")

func setUpNativeHandlers()                                {}
func videoInit(int32) error                               { return errNoVideo }
func videoStart() error                                   { return errNoVideo }
func videoStop()                                          {}
func videoSetRateControl(int32, bool, int32, int32) error { return errNoVideo }
func videoLogStatus() string                              { return "" }
func videoGetEDID() (string, error)                       { return "", errNoVideo }
func videoSetEDID(string) error                           { return errNoVideo }
func videoRequestIDR()                                    {}
func videoSetEncoder(int32) error                         { return errNoVideo }
func crash()                                              { panic(errNoVideo) }
