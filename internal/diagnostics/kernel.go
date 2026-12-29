package diagnostics

// LogKernelInfo logs kernel modules and GPIO state.
func (d *Diagnostics) LogKernelInfo() {
	d.logger.Info().Msg("--- Kernel Info ---")

	// Loaded modules (filtered for relevant ones)
	d.runShellLog("lsmod (filtered)", "lsmod | grep -iE 'usb|hid|dwc|tc358743|rkisp|rkcif|v4l2' || true")

	// GPIO state
	d.runShellLog("GPIO state", "cat /sys/kernel/debug/gpio 2>/dev/null | head -50 || true")
}

// LogDmesgTail logs the last 200 lines of dmesg.
func (d *Diagnostics) LogDmesgTail() {
	d.logger.Info().Msg("--- dmesg tail ---")
	d.runShellLog("dmesg tail", "dmesg | tail -200")
}
