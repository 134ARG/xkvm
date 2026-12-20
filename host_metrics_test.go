package kvm

import (
	"net"
	"testing"
)

func TestHostMetricInputs(t *testing.T) {
	var m metricInputs
	first, second := net.Pipe()
	defer first.Close()
	defer second.Close()
	up := func(ms int64) VFDHostMetrics { return VFDHostMetrics{Connected: true, UpdatedAt: ms} }
	m.update(first, up(100))
	if got := m.current(100).Transport; got != "tcp" {
		t.Fatal(got)
	}
	m.update(nil, up(101))
	m.update(second, up(1200))
	m.update(first, VFDHostMetrics{})
	if got := m.current(1200).Transport; got != "usb" {
		t.Fatal("TCP takeover hid fresh USB input")
	}
	if got := m.current(5101).Transport; got != "tcp" {
		t.Fatal("did not fall back after stale USB")
	}
	m.update(nil, up(5200))
	m.update(nil, VFDHostMetrics{})
	if got := m.current(5300).Transport; got != "tcp" {
		t.Fatal("unplug discarded TCP")
	}
	m.update(second, VFDHostMetrics{})
	if m.current(5301).Connected {
		t.Fatal("still connected")
	}
}

func TestUSBMetricsPayload(t *testing.T) {
	defer receiveUSBMetrics(nil)
	for _, line := range []string{"bad", "{}", "null", `{"seq":5,"metrics":null}`} {
		if receiveUSBMetrics([]byte(line)) != 0 {
			t.Fatal("acknowledged invalid metrics")
		}
	}
	line := []byte(`{"seq":1234,"ts":1,"metrics":{"cpu":{"util":31.2},"temp":{"cpu":61},"net":{"rx_bytes":500},"sys":{"uptime":128}}}`)
	if receiveUSBMetrics(line) != 1234 {
		t.Fatal("missing ACK")
	}
	m, _ := rpcGetVFDHostMetrics()
	if m.Transport != "usb" || !m.Connected || *m.CPUUtil != 31.2 || *m.CPUTemp != 61 || *m.NetRxBytes != 500 || *m.UptimeSec != 128 {
		t.Fatalf("wrong snapshot: %+v", m)
	}
	receiveUSBMetrics(nil)
	if m, _ := rpcGetVFDHostMetrics(); m.Connected {
		t.Fatal("connection kept on unplug")
	}
}

func TestRejectUnknownMetricsTransport(t *testing.T) {
	if rpcSetVFDConfig(VFDConfig{HostMetricsListenPort: 9101, HostMetricsTransport: "other"}) == nil {
		t.Fatal("unsupported transport saved")
	}
}
