//go:build linux

package vfd

/*
#cgo linux,arm64 CFLAGS: -I${SRCDIR}/lib/aarch64/static
#cgo linux,arm64 LDFLAGS: ${SRCDIR}/lib/aarch64/static/libch347.a -lpthread
#cgo linux,amd64 CFLAGS: -I${SRCDIR}/lib/x64/static
#cgo linux,amd64 LDFLAGS: ${SRCDIR}/lib/x64/static/libch347.a -lpthread
#include "xkvm_vfd.h"
#include "vfd.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type HostMetrics struct {
	CPUUtil     float64
	RAMUtil     float64
	GPUUtil     float64
	CPUTemp     float64
	GPUTemp     float64
	NetRxBytes  float64
	NetTxBytes  float64
	UptimeSec   int
	FailedUnits int
	Connected   bool
}

func Init(devicePath string) error {
	cPath := C.CString(devicePath)
	defer C.free(unsafe.Pointer(cPath))

	if ret := C.xkvm_vfd_init(cPath); ret != 0 {
		return fmt.Errorf("vfd init failed: %d", int(ret))
	}
	return nil
}

func Shutdown() {
	C.xkvm_vfd_shutdown()
}

func setBrightness(level int) {
	C.vfd_set_brightness(C.uint8_t(level))
}

func setTheme(theme string) {
	value := C.XKVM_VFD_THEME_NUMERIC
	switch theme {
	case "smart_trends":
		value = C.XKVM_VFD_THEME_SMART_TRENDS
	case "smart_numeric":
		value = C.XKVM_VFD_THEME_SMART_NUMERIC
	case "dense":
		value = C.XKVM_VFD_THEME_DENSE
	case "triple_bar":
		value = C.XKVM_VFD_THEME_TRIPLE_BAR
	case "cpu":
		value = C.XKVM_VFD_THEME_CPU
	case "mika":
		value = C.XKVM_VFD_THEME_MIKA
	}
	C.xkvm_vfd_set_theme(C.int(value))
}

func updateSmartTrends(trends [4]smartTrend) {
	var frame [4]C.xkvm_vfd_smart_trend_t
	for i, trend := range trends {
		frame[i].metric = C.int(trend.metric)
		frame[i].value = C.double(trend.value)
		for x, level := range trend.levels {
			frame[i].levels[x] = C.uint8_t(level)
		}
	}
	C.xkvm_vfd_update_smart_trends(&frame[0])
}

func UpdateHostMetrics(metrics HostMetrics) {
	C.xkvm_vfd_update_host_metrics(&C.xkvm_vfd_host_metrics_t{
		cpu_util:     C.double(metrics.CPUUtil),
		ram_util:     C.double(metrics.RAMUtil),
		gpu_util:     C.double(metrics.GPUUtil),
		cpu_temp:     C.double(metrics.CPUTemp),
		gpu_temp:     C.double(metrics.GPUTemp),
		net_rx_bytes: C.double(metrics.NetRxBytes),
		net_tx_bytes: C.double(metrics.NetTxBytes),
		uptime_sec:   C.int(metrics.UptimeSec),
		failed_units: C.int(metrics.FailedUnits),
		connected:    C.bool(metrics.Connected),
	})
}
