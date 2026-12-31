package kvm

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/134ARG/xkvm/internal/usbgadget"
)

var (
	gadget *usbgadget.UsbGadget
	// One control-plane lock spans preflight, hardware, file commit and
	// rollback. The input hot path only reads the atomic readiness flag.
	usbLifecycle sync.Mutex
)

func initUsbGadget(ctx context.Context) func() {
	config := currentConfig()
	var receiver usbgadget.HostMetricsHandler
	if config.HostMetrics.Transport == hostMetricsUSB && config.needsHostMetrics() {
		receiver = receiveUSBMetrics
	}
	gadget = usbgadget.New("xkvm", usbLogger, receiver, func() {
		sessionInputMu.Lock()
		defer sessionInputMu.Unlock()
		if s := getCurrentSession(); s != nil {
			s.cancelMacro()
			s.resetKeepAliveTime()
		}
	})
	gadget.SetOnKeyboardStateChange(func(state usbgadget.KeyboardState) {
		if cs := getCurrentSession(); cs != nil {
			cs.reportHidRPCKeyboardLedState(state)
		}
	})

	gadget.SetOnKeysDownChange(func(state usbgadget.KeysDownState) {
		if cs := getCurrentSession(); cs != nil {
			cs.enqueueKeysDownState(state)
		}
	})

	gadget.SetOnKeepAliveReset(func() {
		if cs := getCurrentSession(); cs != nil {
			cs.resetKeepAliveTime()
		}
	})

	initial := checkUSBState(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		last := initial
		for tick := 1; ; tick++ {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			var status usbStatus
			if gadget.Rebuilding() {
				status.Phase = "reconfiguring"
				status.Host = "unknown"
			} else {
				status = checkUSBState(tick%2 == 0)
			}
			if !reflect.DeepEqual(last, status) {
				if s := getCurrentSession(); s != nil {
					writeJSONRPCEvent("usbStatus", status, s)
					if last.Host != status.Host {
						writeJSONRPCEvent("usbState", status.Host, s)
					}
				}
				last = status
			}
		}
	}()
	return func() {
		<-done
		usbLifecycle.Lock()
		defer usbLifecycle.Unlock()
		if err := gadget.Close(); err != nil {
			usbLogger.Warn().Err(err).Msg("failed to close USB gadget")
		}
	}
}

func rpcKeyboardReport(modifier byte, keys []byte) error {
	if !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.KeyboardReport(modifier, keys)
}

func rpcKeypressReport(key byte, press bool) error {
	if !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.KeypressReport(key, press)
}

func rpcAbsMouseReport(x int, y int, buttons uint8) error {
	if !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.AbsMouseReport(x, y, buttons)
}

func rpcRelMouseReport(dx int8, dy int8, buttons uint8) error {
	if !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.RelMouseReport(dx, dy, buttons)
}

func rpcWheelReport(wheelY int8) error { return scrollMouse(wheelY, 0) }

func scrollMouse(wheelY, wheelX int8) error {
	if !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.WheelReport(wheelY, wheelX)
}

func rpcGetKeyboardLedState() (state usbgadget.KeyboardState) {
	if !gadget.IsInitialized() {
		return usbgadget.KeyboardState{}
	}
	return gadget.GetKeyboardState()
}

func rpcGetKeysDownState() (state usbgadget.KeysDownState) {
	if !gadget.IsInitialized() {
		return usbgadget.KeysDownState{}
	}
	return gadget.GetKeysDownState()
}

type usbStatus struct {
	usbgadget.Status
	Media *VirtualMediaState `json:"media"`
}

func currentUSBStatus() usbStatus { return checkUSBState(false) }

func checkUSBState(maintain bool) usbStatus {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	if gadget == nil {
		return usbStatus{Status: usbgadget.Status{Phase: "disabled", Host: "unknown"}}
	}
	if maintain {
		c := currentConfig().USB
		if err := gadget.Maintain(c.Identity, c.Devices); err != nil {
			usbLogger.Warn().Err(err).Msg("USB recovery pending")
		}
	}
	status := usbStatus{Status: gadget.Status()}
	var err error
	status.Media, err = mountedMedia()
	if err != nil {
		status.Error = err.Error()
	}
	events.USB(status.Host)
	return status
}

func updateUSB(edit func(*USBConfig)) error {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	if gadget == nil {
		return fmt.Errorf("USB gadget not initialized")
	}
	next := currentConfig().USB
	edit(&next)
	if next == currentConfig().USB {
		return nil
	}
	return commitUSB(next, func(c *Config) error { c.USB = next; return nil })
}

// Caller holds usbLifecycle until commitConfig has either committed or
// re-applied the last good snapshot. No mount can sneak between those steps.
func commitUSB(next USBConfig, edit func(*Config) error) error {
	if err := next.Identity.Validate(next.Devices); err != nil {
		return err
	}
	if err := gadget.CheckUnmounted(); err != nil {
		return err
	}
	return events.USBChange("usb.reconfigured", func() error {
		return updateDeviceConfig(edit, func(c *Config) error { return gadget.Configure(c.USB.Identity, c.USB.Devices) })
	})
}

func rpcGetUsbEmulationState() (bool, error) {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	return gadget.IsUDCBound()
}

func rpcSetUsbEmulationState(enabled bool) error {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	if gadget == nil {
		return fmt.Errorf("USB gadget unavailable")
	}
	c := currentConfig().USB
	kind := "usb.disabled"
	if enabled {
		kind = "usb.enabled"
	}
	return events.USBChange(kind, func() error { return gadget.SetEnabled(enabled, c.Identity, c.Devices) })
}

func rpcGetUsbConfig() usbgadget.Config { return currentConfig().USB.Identity }

func rpcSetUsbConfig(usbConfig usbgadget.Config) error {
	return updateUSB(func(c *USBConfig) { c.Identity = usbConfig })
}

func rpcGetUsbDevices() usbgadget.Devices { return currentConfig().USB.Devices }

func rpcSetUsbDevices(usbDevices usbgadget.Devices) error {
	return updateUSB(func(c *USBConfig) { c.Devices = usbDevices })
}

// []byte also accepts base64 input. The keyboard protocol uses an array
// of numeric key codes, with no null or implicit zero entries.
func keyboardReport(p rpcParams) (any, error) {
	var modifier byte
	var keys []*byte
	if err := p.bind(rpcField{"modifier", &modifier}, rpcField{"keys", &keys}); err != nil {
		return nil, err
	}
	report := make([]byte, len(keys))
	for i, key := range keys {
		if key == nil {
			return nil, fmt.Errorf("%w: null key", errInvalidParams)
		}
		report[i] = *key
	}
	return nil, rpcKeyboardReport(modifier, report)
}

func mouseReport[T int | int8](x, y string, fn func(T, T, uint8) error) rpcCall {
	return func(p rpcParams) (any, error) {
		var a, b T
		var buttons uint8
		if err := p.bind(rpcField{x, &a}, rpcField{y, &b}, rpcField{"buttons", &buttons}); err != nil {
			return nil, err
		}
		return nil, fn(a, b, buttons)
	}
}
