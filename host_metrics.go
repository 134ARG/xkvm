package kvm

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

const (
	hostMetricsTCP = "tcp"
	hostMetricsUSB = "usb"
)

// USB is the primary source while fresh. Keep a separate TCP sample so
// unplugging USB, or a late close of an older connection, cannot erase it.
type metricInputs struct {
	usb, tcp VFDHostMetrics
	owner    net.Conn
}

func (m *metricInputs) current(now int64) VFDHostMetrics {
	for _, sample := range []VFDHostMetrics{m.usb, m.tcp} {
		age := now - sample.UpdatedAt
		if sample.Connected && age >= 0 && age < hostMetricsReadTimeout.Milliseconds() {
			return sample
		}
	}
	return VFDHostMetrics{}
}

func (m *metricInputs) update(conn net.Conn, sample VFDHostMetrics) {
	if conn == nil {
		sample.Transport = hostMetricsUSB
		m.usb = sample
	} else if sample.Connected {
		sample.Transport = hostMetricsTCP
		m.tcp = sample
		m.owner = conn
	} else if m.owner == conn {
		m.tcp = VFDHostMetrics{}
		m.owner = nil
	}
}

var hostInputs struct {
	sync.Mutex
	metricInputs
	expiry *time.Timer
}

// Never block the USB IO loop on a slow VFD child pipe. The VFD only
// needs the latest snapshot, not every intermediate update.
var metricsChanged = make(chan struct{}, 1)

func notifyMetricsChanged() {
	select {
	case metricsChanged <- struct{}{}:
	default:
	}
}

func publishMetrics(conn net.Conn, sample VFDHostMetrics) {
	hostInputs.Lock()
	hostInputs.update(conn, sample)
	if conn == nil {
		if hostInputs.expiry != nil {
			hostInputs.expiry.Stop()
		}
		if sample.Connected {
			// A stopped host process does not disconnect the USB cable.
			hostInputs.expiry = time.AfterFunc(hostMetricsReadTimeout, notifyMetricsChanged)
		}
	}
	hostInputs.Unlock()
	notifyMetricsChanged()
}

func rpcGetVFDHostMetrics() (VFDHostMetrics, error) {
	hostInputs.Lock()
	defer hostInputs.Unlock()
	return hostInputs.current(time.Now().UnixMilli()), nil
}

func decodeMetrics(line []byte) (hostMetricsPayload, error) {
	var payload hostMetricsPayload
	if err := json.Unmarshal(line, &payload); err != nil {
		return payload, err
	}
	if payload.Metrics == nil {
		return payload, errors.New("missing metrics object")
	}
	return payload, nil
}

func receiveUSBMetrics(line []byte) uint64 {
	if line == nil {
		publishMetrics(nil, VFDHostMetrics{})
		return 0
	}
	payload, err := decodeMetrics(line)
	if err != nil {
		return 0
	}
	publishMetrics(nil, hostMetricsFromPayload(payload, true))
	return payload.Seq
}
