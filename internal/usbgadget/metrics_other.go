//go:build !linux

package usbgadget

import "errors"

func (u *UsbGadget) attachMetrics() error { return errors.New("FunctionFS requires Linux") }
func (u *UsbGadget) detachMetrics() error { return nil }
