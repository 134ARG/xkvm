// Package diagnostics provides comprehensive system diagnostics logging
// for crash analysis, debugging, and troubleshooting.
package diagnostics

import (
	"io"

	"github.com/rs/zerolog"
)

// DataChannelInfo contains information about a WebRTC data channel.
type DataChannelInfo struct {
	Label string
	State string
}

// SessionInfo contains session-related diagnostic information.
type SessionInfo struct {
	HasCurrentSession  bool
	ICEConnectionState string
	SignalingState     string
	ConnectionState    string
	DataChannels       []DataChannelInfo
}

type Diagnostics struct {
	logger zerolog.Logger
}

// Write collects diagnostics only when a user requests a download.
func Write(w io.Writer, session SessionInfo) {
	d := Diagnostics{logger: zerolog.New(w)}
	d.LogSystemInfo()
	d.LogDeviceFiles()
	d.LogUSBGadget()
	d.LogNetworking()
	d.LogSessionInfo(session)
	d.LogGoRuntime()
	d.LogKernelInfo()
	d.LogDmesgTail()
}
