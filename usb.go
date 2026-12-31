package kvm

import (
	"fmt"
	"sync"
	"time"

	"github.com/134ARG/xkvm/internal/usbgadget"
)

var gadget *usbgadget.UsbGadget

// initUsbGadget initializes the USB gadget.
// call it only after the config is loaded.
func initUsbGadget() {
	config := *currentConfig()
	var err error
	var receiver usbgadget.HostMetricsHandler
	if config.HostMetrics.Transport == hostMetricsUSB && config.needsHostMetrics() {
		receiver = receiveUSBMetrics
	}
	gadget, err = usbgadget.NewUsbGadget(
		"xkvm",
		&config.USB.Devices,
		&config.USB.Identity,
		usbLogger,
		usbgadget.WithHostMetrics(receiver),
	)
	if err != nil {
		usbLogger.Error().Err(err).Msg("failed to initialize USB gadget")
		gadget = nil
		return
	}

	// Start health check monitoring

	go func() {
		for {
			checkUSBState()
			time.Sleep(500 * time.Millisecond)
		}
	}()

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

	gadget.StartKeyboardLedListener()
}

func rpcKeyboardReport(modifier byte, keys []byte) error {
	if gadget == nil || !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.KeyboardReport(modifier, keys)
}

func rpcKeypressReport(key byte, press bool) error {
	if gadget == nil || !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.KeypressReport(key, press)
}

func rpcAbsMouseReport(x int, y int, buttons uint8) error {
	if gadget == nil || !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.AbsMouseReport(x, y, buttons)
}

func rpcRelMouseReport(dx int8, dy int8, buttons uint8) error {
	if gadget == nil || !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.RelMouseReport(dx, dy, buttons)
}

func rpcWheelReport(wheelY int8) error { return scrollMouse(wheelY, 0) }

func scrollMouse(wheelY, wheelX int8) error {
	if gadget == nil || !gadget.IsInitialized() {
		return fmt.Errorf("USB gadget not initialized")
	}
	return gadget.WheelReport(wheelY, wheelX)
}

func rpcGetKeyboardLedState() (state usbgadget.KeyboardState) {
	if gadget == nil || !gadget.IsInitialized() {
		return usbgadget.KeyboardState{}
	}
	return gadget.GetKeyboardState()
}

func rpcGetKeysDownState() (state usbgadget.KeysDownState) {
	if gadget == nil || !gadget.IsInitialized() {
		return usbgadget.KeysDownState{}
	}
	return gadget.GetKeysDownState()
}

var (
	usbState     = "unknown"
	usbStateLock sync.Mutex
)

// currentUSBState returns the last observed USB state under the lock.
func currentUSBState() string {
	usbStateLock.Lock()
	defer usbStateLock.Unlock()
	return usbState
}

func triggerUSBStateUpdate(state string) {
	go func() {
		cs := getCurrentSession()
		if cs == nil {
			usbLogger.Info().Msg("No active RPC session, skipping USB state update")
			return
		}
		writeJSONRPCEvent("usbState", state, cs)
	}()
}

func checkUSBState() {
	if gadget == nil || !gadget.IsInitialized() {
		return
	}

	usbStateLock.Lock()
	defer usbStateLock.Unlock()

	newState := gadget.GetUsbState()
	events.USB(newState)

	usbLogger.Trace().Str("old", usbState).Str("new", newState).Msg("Checking USB state")

	if newState == usbState {
		return
	}

	usbLogger.Info().Str("from", usbState).Str("to", newState).Msg("USB state changed")
	usbState = newState

	triggerUSBStateUpdate(newState)
}

func updateUSB(edit func(*Config) error) error {
	if gadget == nil {
		return fmt.Errorf("USB gadget not initialized")
	}
	return updateDeviceConfig(edit, func(c *Config) error {
		return events.USBChange("usb.reconfigured", func() error {
			return gadget.UpdateGadgetConfig(c.USB.Identity, c.USB.Devices)
		})
	})
}

func rpcGetUsbEmulationState() (bool, error) {
	return gadget.IsUDCBound()
}

func rpcSetUsbEmulationState(enabled bool) error {
	if enabled {
		return events.USBChange("usb.enabled", gadget.BindUDC)
	} else {
		return events.USBChange("usb.disabled", gadget.UnbindUDC)
	}
}

func rpcGetUsbConfig() usbgadget.Config { return currentConfig().USB.Identity }

func rpcSetUsbConfig(usbConfig usbgadget.Config) error {
	return updateUSB(func(c *Config) error {
		c.USB.Identity = usbConfig
		return nil
	})
}

func rpcGetUsbDevices() usbgadget.Devices { return currentConfig().USB.Devices }

func rpcSetUsbDevices(usbDevices usbgadget.Devices) error {
	return updateUSB(func(c *Config) error {
		c.USB.Devices = usbDevices
		return nil
	})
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
