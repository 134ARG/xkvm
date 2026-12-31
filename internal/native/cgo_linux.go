//go:build linux && !hosttest

// TODO: use a generator to generate the cgo code for the native functions
// there's too much boilerplate code to write manually

package native

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/rs/zerolog"
)

/*
#cgo LDFLAGS: -Lcgo/lib -ljknative
#cgo CFLAGS: -Icgo/include
#cgo linux,arm64 LDFLAGS: -Lcgo/lib -ljknative -lrockit -lrockchip_mpp
#cgo linux,amd64 LDFLAGS: -Lcgo/lib -ljknative
#include "ctrl.h"
#include <stdlib.h>

typedef const char cchar_t;
typedef const uint8_t cuint8_t;

extern void xkvm_go_log_handler(int level, cchar_t *filename, cchar_t *funcname, int line, cchar_t *message);
static inline void xkvm_cgo_setup_log_handler() {
    xkvm_set_log_handler(&xkvm_go_log_handler);
}

extern void xkvm_go_video_state_handler(xkvm_video_state_t *state);
static inline void xkvm_cgo_setup_video_state_handler() {
    xkvm_set_video_state_handler(&xkvm_go_video_state_handler);
}

typedef const xkvm_frame_timing_t cframe_timing_t;
extern void xkvm_go_video_handler(cuint8_t *frame, ssize_t len, cframe_timing_t *timing);
static inline void xkvm_cgo_setup_video_handler() {
    xkvm_set_video_handler(&xkvm_go_video_handler);
}
*/
import "C"

//export xkvm_go_video_state_handler
func xkvm_go_video_state_handler(state *C.xkvm_video_state_t) {
	videoState := VideoState{
		Ready:          bool(state.ready),
		Streaming:      VideoStreamingStatus(state.streaming),
		Error:          C.GoString(state.error),
		Width:          int(state.width),
		Height:         int(state.height),
		FramePerSecond: float64(state.frame_per_second),
	}
	publishState(videoStateChan, videoState)
}

//export xkvm_go_log_handler
func xkvm_go_log_handler(level C.int, filename *C.cchar_t, funcname *C.cchar_t, line C.int, message *C.cchar_t) {
	logMessage := nativeLogMessage{
		Level:    zerolog.Level(level),
		Message:  C.GoString(message),
		File:     C.GoString(filename),
		FuncName: C.GoString(funcname),
		Line:     int(line),
	}

	logChan <- logMessage
}

//export xkvm_go_video_handler
func xkvm_go_video_handler(frame *C.cuint8_t, len C.ssize_t, t *C.cframe_timing_t) {
	videoFrameChan <- videostream.Frame{
		Data:        C.GoBytes(unsafe.Pointer(frame), C.int(len)),
		CaptureUS:   uint64(t.capture_us),
		SubmittedUS: uint64(t.submitted_us),
		EncodedUS:   uint64(t.encoded_us),
		Generation:  uint32(t.generation),
		Codec:       int32(t.codec),
		MaxReencode: int32(t.max_reencode),
	}
}

func setUpNativeHandlers() {
	C.xkvm_cgo_setup_log_handler()
	C.xkvm_cgo_setup_video_state_handler()
	C.xkvm_cgo_setup_video_handler()
}

func videoInit(bitrateKbps int32) error {
	bitrateC := C.int32_t(bitrateKbps)

	ret := C.xkvm_video_init(bitrateC)
	if ret != 0 {
		return fmt.Errorf("failed to initialize video: %d", ret)
	}
	return nil
}

func videoStart() error {
	if rc := C.xkvm_video_start(); rc != 0 {
		return syscall.Errno(rc)
	}
	return nil
}

func videoStop() {
	C.xkvm_video_stop()
}

func videoLogStatus() string {
	logStatus := C.xkvm_video_log_status()
	defer C.free(unsafe.Pointer(logStatus))

	encoder := C.xkvm_video_encoder_status()
	defer C.free(unsafe.Pointer(encoder))
	if status := C.GoString(encoder); status != "" {
		return status + "\n" + C.GoString(logStatus)
	}
	return C.GoString(logStatus)
}

func videoGetBitrateKbps() (int32, error) {
	bitrateKbps := C.xkvm_video_get_bitrate_kbps()
	return int32(bitrateKbps), nil
}

func videoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
	rc := C.xkvm_video_set_rate_control(C.int32_t(bitrateKbps), C.bool(cbr), C.int32_t(gop), C.int32_t(maxReencode))
	if rc > 0 {
		return syscall.Errno(rc)
	}
	if rc < 0 {
		return fmt.Errorf("invalid bitrate/GOP/re-encode limit: %v/%d/%d", bitrateKbps, gop, maxReencode)
	}
	return nil
}

func videoGetEDID() (string, error) {
	edidCStr := C.xkvm_video_get_edid_hex()
	if edidCStr == nil {
		return "", fmt.Errorf("failed to read HDMI EDID")
	}
	defer C.free(unsafe.Pointer(edidCStr))
	return C.GoString(edidCStr), nil
}

func videoSetEDID(edid string) error {
	edidCStr := C.CString(edid)
	defer C.free(unsafe.Pointer(edidCStr))
	if C.xkvm_video_set_edid(edidCStr) != 0 {
		return fmt.Errorf("failed to set HDMI EDID")
	}
	return nil
}

func videoGetEncoder() (int32, error) {
	encoder := C.xkvm_video_get_encoder()
	return int32(encoder), nil
}

func videoRequestIDR() {
	// Only sets an atomic flag; never wait for concurrent device setup.
	C.xkvm_video_request_idr()
}

func videoSetEncoder(encoder int32) error {
	rc := C.xkvm_video_set_encoder(C.int32_t(encoder))
	if rc > 0 {
		return syscall.Errno(rc)
	}
	if rc < 0 {
		return fmt.Errorf("invalid video codec: %d", encoder)
	}
	return nil
}

// DO NOT USE THIS FUNCTION IN PRODUCTION
// This is only for testing purposes
func crash() {
	C.xkvm_crash()
}
