package kvm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

func useTestConfig(t *testing.T, dir string) {
	t.Helper()
	cfg := getDefaultConfig()
	old, path := liveConfig.Swap(&cfg), configPath
	configPath = filepath.Join(dir, "kvm_config.json")
	t.Cleanup(func() {
		liveConfig.Store(old)
		configPath = path
	})
}

func readTestConfig(t *testing.T, path string) Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err = json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestConfigLoadCompatibility(t *testing.T) {
	useTestConfig(t, t.TempDir())
	load := func(text string) *Config {
		t.Helper()
		if text != "" {
			if err := os.WriteFile(configPath, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		liveConfig.Store(nil)
		LoadConfig()
		return currentConfig()
	}
	fresh := load("")
	if fresh.HostMetricsTransport != hostMetricsUSB {
		t.Fatal("new installations must default to USB")
	}
	legacy := load(`{"network_config":{"ipv4_mode":"disabled"},"keyboard_layout":"en_US","usb_devices":{"keyboard":false},"usb_config":null,"jiggler_config":null,"video_playout_max_ms":null}`)
	if legacy.HostMetricsTransport != hostMetricsTCP || legacy.KeyboardLayout != "en-US" ||
		legacy.UsbDevices.Keyboard || !legacy.UsbDevices.MassStorage ||
		legacy.UsbConfig != fresh.UsbConfig || legacy.JigglerConfig != fresh.JigglerConfig ||
		legacy.PlayoutMaxMS != nil {
		t.Fatal("old file lost its defaults, migration or explicit null")
	}
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || bytes.Contains(data, []byte("network_config")) {
		t.Fatal("persisted obsolete network settings", err)
	}
	invalid := load(`{"usb_devices":{"keyboard":false},"video_playout_max_ms":20,"vfd_enabled":"bad"}`)
	if !reflect.DeepEqual(fresh, invalid) {
		t.Fatal("partially decoded config leaked into fallback")
	}
}

func TestConfigAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	useTestConfig(t, dir)
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	oldFile, err := os.Open(configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer oldFile.Close()
	prev := currentConfig()
	if err = rpcSetKeyboardLayout("de-DE"); err != nil {
		t.Fatal(err)
	}
	var original Config
	if err = json.NewDecoder(oldFile).Decode(&original); err != nil || !reflect.DeepEqual(original, *prev) {
		t.Fatal("save modified the previously opened file", err)
	}
	if got := readTestConfig(t, configPath); got.KeyboardLayout != "de-DE" || !reflect.DeepEqual(got, *currentConfig()) {
		t.Fatal("file and published snapshot disagree")
	}
	if err = SaveBackupConfig(); err != nil {
		t.Fatal(err)
	}
	if got := readTestConfig(t, configPath+".bak"); !reflect.DeepEqual(got, *currentConfig()) {
		t.Fatal("backup mismatch")
	}
}

func TestConfigFailedEditAndSave(t *testing.T) {
	dir := t.TempDir()
	useTestConfig(t, dir)
	if err := updateConfig(func(c *Config) error {
		c.KeyboardMacros = []KeyboardMacro{{Steps: []KeyboardMacroStep{{Keys: []string{"A"}, Modifiers: []string{"Shift"}}}}}
		c.WakeOnLanDevices = []WakeOnLanDevice{{Name: "old"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	prev := currentConfig()
	initial := readTestConfig(t, configPath)
	rejected := errors.New("invalid settings")
	err := updateConfig(func(c *Config) error {
		c.KeyboardMacros[0].Steps[0].Keys[0] = "B"
		c.KeyboardMacros[0].Steps[0].Modifiers[0] = "Alt"
		c.WakeOnLanDevices[0].Name = "new"
		*c.PlayoutMaxMS = 20
		c.UsbDevices.Keyboard = false
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	if err := updateConfig(func(c *Config) error { c.VideoQualityFactor = math.NaN(); return nil }); err == nil {
		t.Fatal("accepted unencodable config")
	}
	if prev != currentConfig() || !reflect.DeepEqual(*prev, initial) || !reflect.DeepEqual(readTestConfig(t, configPath), initial) {
		t.Fatal("failed transaction modified the live or persisted config")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary file left behind: %v %v", files, err)
	}
}

func TestConfigFailedRenameRestoresDevice(t *testing.T) {
	dir := t.TempDir()
	useTestConfig(t, dir)
	old := currentConfig()
	var applied []int
	err := updateDeviceConfig(func(c *Config) error { c.VFDBrightness = 100; return nil }, func(c *Config) error {
		applied = append(applied, c.VFDBrightness)
		// Fail at rename, after staging and applying the device setting.
		if len(applied) == 1 {
			if err := os.Mkdir(configPath, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if currentConfig() != old {
			t.Fatal("published before rename")
		}
		return nil
	})
	if err == nil || currentConfig() != old || !reflect.DeepEqual(applied, []int{100, old.VFDBrightness}) {
		t.Fatalf("rollback: %v %v", applied, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary file left behind: %v %v", files, err)
	}
	if err := rpcResetConfig(); err == nil || currentConfig() != old {
		t.Fatal("failed reset published defaults")
	}
	if err := rpcSetTLSState(TLSState{Mode: "self-signed"}); err == nil || currentConfig() != old {
		t.Fatal("failed TLS update published mode")
	}
}

func TestConfigConcurrentSnapshots(t *testing.T) {
	useTestConfig(t, t.TempDir())
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	original := currentConfig()
	const n = 12
	var writers sync.WaitGroup
	done := make(chan struct{})
	var reader sync.WaitGroup
	reader.Add(1)
	go func() {
		defer reader.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			state, _ := rpcGetGPIOConfig()
			if state.PwrLine != state.RstLine {
				t.Errorf("mixed GPIO snapshot: %+v", state)
				return
			}
			data, err := os.ReadFile(configPath)
			var disk Config
			if err != nil || json.Unmarshal(data, &disk) != nil || disk.GPIOPwrLine != disk.GPIORstLine {
				t.Errorf("incomplete file during replacement: %v", err)
				return
			}
		}
	}()
	for i := range n {
		writers.Add(1)
		go func() {
			defer writers.Done()
			if err := updateConfig(func(c *Config) error { c.NativeMaxRestart++; return nil }); err != nil {
				t.Error(err)
			}
			if err := rpcSetGPIOConfig(GPIOConfig{PwrLine: i, RstLine: i}); err != nil {
				t.Error(err)
			}
			if err := rpcSetKeyboardLayout(fmt.Sprintf("layout-%d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	writers.Wait()
	close(done)
	reader.Wait()
	got := currentConfig()
	if got.NativeMaxRestart != n || got.GPIOPwrLine < 0 || got.KeyboardLayout == original.KeyboardLayout || !reflect.DeepEqual(*got, readTestConfig(t, configPath)) {
		t.Fatal("lost concurrent change")
	}
	if original.NativeMaxRestart != 0 || original.GPIOPwrLine != -1 {
		t.Fatal("modified original snapshot")
	}
}

func TestSetupPublishesOnlyAfterSave(t *testing.T) {
	dir := t.TempDir()
	useTestConfig(t, dir)
	initial := currentConfig()
	setup := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/device/setup", bytes.NewBufferString(body))
		handleSetup(c)
		return w
	}
	if w := setup(`{"localAuthMode":"password"}`); w.Code != 400 || currentConfig() != initial {
		t.Fatal("invalid setup changed auth mode")
	}
	path := configPath
	configPath = dir
	if w := setup(`{"localAuthMode":"password","password":"example"}`); w.Code != 500 || w.Header().Get("Set-Cookie") != "" || currentConfig() != initial {
		t.Fatalf("uncommitted session: status %d", w.Code)
	}
	configPath = path
	if w := setup(`{"localAuthMode":"noPassword"}`); w.Code != 200 || currentConfig().LocalAuthMode != "noPassword" {
		t.Fatal("failed to retry setup")
	}
	if setLoginToken(initial, "stale") {
		t.Fatal("stale login replaced newer auth settings")
	}
}

func TestConfigSymlink(t *testing.T) {
	useTestConfig(t, t.TempDir())
	target := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(target, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, configPath); err != nil {
		t.Fatal(err)
	}
	if err := rpcSetKeyboardLayout("fr-FR"); err != nil {
		t.Fatal(err)
	}
	if link, err := os.Readlink(configPath); err != nil || link != target {
		t.Fatal("replaced symlink", err)
	}
	if readTestConfig(t, target).KeyboardLayout != "fr-FR" {
		t.Fatal("target not updated")
	}
}

func TestJigglerFailedReplacement(t *testing.T) {
	useTestConfig(t, t.TempDir())
	old := scheduler
	scheduler = nil
	defer func() {
		if scheduler != nil {
			_ = scheduler.Shutdown()
		}
		scheduler = old
	}()
	settings := currentConfig().JigglerConfig
	if err := rpcSetJigglerConfig(settings); err != nil {
		t.Fatal(err)
	}
	before, running := currentConfig(), scheduler
	settings.ScheduleCronTab = "not a schedule"
	if err := rpcSetJigglerConfig(settings); err == nil {
		t.Fatal("accepted invalid schedule")
	}
	settings.ScheduleCronTab = "0 */2 * * * *"
	configPath = t.TempDir()
	if err := rpcSetJigglerConfig(settings); err == nil {
		t.Fatal("saved over directory")
	}
	if scheduler != running || len(running.Jobs()) != 1 || currentConfig() != before {
		t.Fatal("lost running job or committed bad config")
	}
}

func TestConfigDeviceReject(t *testing.T) {
	useTestConfig(t, t.TempDir())
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	previous := currentConfig()
	rejected := errors.New("device rejected update")
	var active string
	err := updateDeviceConfig(func(c *Config) error { c.EdidString = "invalid"; return nil }, func(c *Config) error {
		active = c.EdidString
		if active == "invalid" {
			return rejected
		}
		return nil
	})
	if !errors.Is(err, rejected) || active != previous.EdidString || currentConfig() != previous || !reflect.DeepEqual(readTestConfig(t, configPath), *previous) {
		t.Fatal("device failure not rolled back", err)
	}
}
