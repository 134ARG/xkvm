package diagnostics

// LogNetworking logs network interface state and configuration.
func (d *Diagnostics) LogNetworking() {
	d.logger.Info().Msg("--- Networking ---")

	// Interface state via ip addr
	d.runCmdLog("interface addresses", "ip", "-brief", "addr", "show")

	// Routing table
	d.runCmdLog("ip route", "ip", "route")

	// DNS config
	d.readFileLog("resolv.conf", "/etc/resolv.conf")
}
