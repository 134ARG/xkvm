package kvm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/134ARG/xkvm/internal/hostevents"
	"github.com/rs/zerolog"
)

func TestHostEventRPCOffline(t *testing.T) {
	oldConfig, oldPath, oldLog := config, configPath, eventLog
	session := currentSessionPtr.Swap(nil)
	dir := t.TempDir()
	config = &Config{HostEventLog: hostevents.Defaults()}
	configPath = filepath.Join(dir, "config.json")
	eventLog = hostevents.Open(filepath.Join(dir, "events"), config.HostEventLog)
	defer func() {
		eventLog.Close()
		config, configPath, eventLog = oldConfig, oldPath, oldLog
		currentSessionPtr.Store(session)
	}()

	events.Note("media.mounted", mediaLabel("/var/lib/xkvm/images/rescue.iso"))
	query := func(q map[string]any) hostevents.Page {
		t.Helper()
		result, err := callRPCHandler(zerolog.Nop(), rpcHandlers["getHostEvents"], map[string]any{"query": q})
		if err != nil {
			t.Fatal(err)
		}
		return result.(hostevents.Page)
	}
	page := query(map[string]any{})
	if page.Count != 1 || page.Events[0].Value != "rescue.iso" {
		t.Fatalf("missing offline event: %+v", page)
	}
	if page = query(map[string]any{"statusOnly": true}); len(page.Events) != 0 || page.Count != 1 {
		t.Fatal("metadata read fetched event contents")
	}
	settings := map[string]any{"enabled": false, "maxDays": float64(7), "maxMiB": float64(4)}
	result, err := callRPCHandler(zerolog.Nop(), rpcHandlers["setHostEventConfig"], map[string]any{"settings": settings})
	if err != nil {
		t.Fatal(err)
	}
	applied := result.(hostevents.Page)
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved Config
	if err = json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	want := hostevents.Config{MaxDays: 7, MaxMiB: 4}
	if saved.HostEventLog != want || applied.Config != want {
		t.Fatalf("wrong settings: %+v", applied.Config)
	}
	events.Note("usb.connected", "")
	if page = query(map[string]any{}); page.Count != 1 {
		t.Fatal("disabled log recorded or erased history")
	}
	if _, err = setHostEventConfig(hostevents.Config{Enabled: true, MaxDays: 1, MaxMiB: 1}, dir); err == nil {
		t.Fatal("saved to directory")
	}
	if config.HostEventLog != want || query(map[string]any{}).Config != want {
		t.Fatal("failed save changed live retention")
	}
}

func TestEventMediaLabels(t *testing.T) {
	for path, want := range map[string]string{"": "", "/dev/nbd0": "", "/some/path/a.iso": "a.iso", "https://example.com/disk?test=1": ""} {
		if got := mediaLabel(path); got != want {
			t.Errorf("mediaLabel(%q)=%q, want %q", path, got, want)
		}
	}
}
