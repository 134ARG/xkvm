package diagnostics

// LogSessionInfo logs WebRTC session diagnostics.
func (d *Diagnostics) LogSessionInfo(info SessionInfo) {
	d.logger.Info().Msg("--- Session Info ---")

	d.logger.Info().
		Bool("has_current_session", info.HasCurrentSession).
		Msg("WebRTC session")

	// Log WebRTC connection states if a session is active
	if info.HasCurrentSession {
		d.logger.Info().
			Str("ice_connection_state", info.ICEConnectionState).
			Str("signaling_state", info.SignalingState).
			Str("connection_state", info.ConnectionState).
			Msg("WebRTC peer connection")

		// Log data channels
		for _, dc := range info.DataChannels {
			d.logger.Info().
				Str("label", dc.Label).
				Str("state", dc.State).
				Msg("WebRTC data channel")
		}
	}
}
