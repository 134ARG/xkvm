package kvm

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/134ARG/xkvm/internal/hostevents"
)

var eventLog *hostevents.Log
var events = hostevents.NewTracker(func(e hostevents.Event) { eventLog.Record(e) })
var eventConfigMu sync.Mutex

func startEventLog() {
	eventLog = hostevents.Open(DataPath("events"), config.HostEventLog)
	events.Note("xkvm.started", GetBuiltAppVersion())
	if failsafeModeActive {
		events.Note("xkvm.failsafe", "")
	}
}

func rpcGetHostEvents(query hostevents.Query) (hostevents.Page, error) {
	return eventLog.Page(query)
}

func rpcSetHostEventConfig(settings hostevents.Config) (hostevents.Page, error) {
	return setHostEventConfig(settings, configPath)
}

func setHostEventConfig(settings hostevents.Config, path string) (hostevents.Page, error) {
	if err := settings.Validate(); err != nil {
		return hostevents.Page{}, err
	}
	// Persist before applying a shorter retention window: pruning is irreversible.
	eventConfigMu.Lock()
	defer eventConfigMu.Unlock()
	configLock.Lock()
	previous := config.HostEventLog
	config.HostEventLog = settings
	err := saveConfigLocked(path)
	if err != nil {
		config.HostEventLog = previous
	}
	configLock.Unlock()
	if err != nil {
		return hostevents.Page{}, err
	}
	return eventLog.Configure(settings)
}

// Never persist remote URLs, query strings, arbitrary paths or RPC payloads.
func mediaLabel(path string) string {
	if path == "" || path == "/dev/nbd0" || strings.Contains(path, "://") {
		return ""
	}
	return filepath.Base(path)
}
