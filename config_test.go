package kvm

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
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

func TestConfigDefaultsAndUnknownFields(t *testing.T) {
	useTestConfig(t, t.TempDir())
	load := func(data string) *Config {
		t.Helper()
		if err := os.WriteFile(configPath, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		liveConfig.Store(nil)
		LoadConfig()
		return currentConfig()
	}
	defaults := getDefaultConfig()
	if got := load("{}"); !reflect.DeepEqual(*got, defaults) || got.HostMetrics.Transport != hostMetricsUSB || got.Auth.Mode != "" {
		t.Fatal("empty file and fresh defaults differ")
	}
	cfg := load(`{"auth":{"mode":"noPassword"},"video":{"playout_max_ms":null},"usb":{"devices":{"keyboard":false}},"unknown":1}`)
	if cfg.Auth.Mode != "noPassword" || cfg.Video.PlayoutMaxMS != nil || cfg.USB.Devices.Keyboard || !cfg.USB.Devices.MassStorage {
		t.Fatal("missing fields, explicit false or null lost")
	}
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || bytes.Contains(data, []byte(`"unknown":`)) {
		t.Fatal("saved unknown field", err)
	}
	invalid := load(`{"video":{"playout_max_ms":20},"vfd":{"enabled":"invalid"}}`)
	if !reflect.DeepEqual(defaults, *invalid) {
		t.Fatal("partial decode leaked into defaults")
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
	if got := readTestConfig(t, configPath); got.Keyboard.Layout != "de-DE" || !reflect.DeepEqual(got, *currentConfig()) {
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
		c.Keyboard.Macros = []KeyboardMacro{{Steps: []KeyboardMacroStep{{Keys: []string{"A"}, Modifiers: []string{"Shift"}}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	prev := currentConfig()
	initial := readTestConfig(t, configPath)
	rejected := errors.New("invalid settings")
	err := updateConfig(func(c *Config) error {
		c.Keyboard.Macros[0].Steps[0].Keys[0] = "B"
		c.Keyboard.Macros[0].Steps[0].Modifiers[0] = "Alt"
		*c.Video.PlayoutMaxMS = 20
		c.USB.Devices.Keyboard = false
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	if err := rpcSetVideoTuning(map[string]any{"bitrate_kbps": 5100.5}); err == nil {
		t.Fatal("accepted fractional bitrate")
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
	err := updateDeviceConfig(func(c *Config) error { c.VFD.Brightness = 100; return nil }, func(c *Config) error {
		applied = append(applied, c.VFD.Brightness)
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
	if err == nil || currentConfig() != old || !reflect.DeepEqual(applied, []int{100, old.VFD.Brightness}) {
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
			if state.Power.Line != state.Reset.Line {
				t.Errorf("mixed GPIO snapshot: %+v", state)
				return
			}
			data, err := os.ReadFile(configPath)
			var disk Config
			if err != nil || json.Unmarshal(data, &disk) != nil || disk.GPIO.Power.Line != disk.GPIO.Reset.Line {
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
			if err := rpcSetGPIOConfig(GPIOConfig{Power: GPIOLine{Line: i}, Reset: GPIOLine{Line: i}}); err != nil {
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
	if got.NativeMaxRestart != n || got.GPIO.Power.Line < 0 || got.Keyboard.Layout == original.Keyboard.Layout || !reflect.DeepEqual(*got, readTestConfig(t, configPath)) {
		t.Fatal("lost concurrent change")
	}
	if original.NativeMaxRestart != 0 || original.GPIO.Power.Line != -1 {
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
	if w := setup(`{"localAuthMode":"noPassword"}`); w.Code != 200 || currentConfig().Auth.Mode != "noPassword" {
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
	if readTestConfig(t, target).Keyboard.Layout != "fr-FR" {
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
	settings := currentConfig().Jiggler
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
	err := updateDeviceConfig(func(c *Config) error { c.Video.EDID = "invalid"; return nil }, func(c *Config) error {
		active = c.Video.EDID
		if active == "invalid" {
			return rejected
		}
		return nil
	})
	if !errors.Is(err, rejected) || active != previous.Video.EDID || currentConfig() != previous || !reflect.DeepEqual(readTestConfig(t, configPath), *previous) {
		t.Fatal("device failure not rolled back", err)
	}
}

//go:embed kvm_config.example.json
var exampleConfig []byte

func TestExampleConfig(t *testing.T) {
	useTestConfig(t, t.TempDir())
	cfg := getDefaultConfig()
	decoder := json.NewDecoder(bytes.NewReader(exampleConfig))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	expected := getDefaultConfig()
	expected.Auth.Mode = "noPassword"
	if !reflect.DeepEqual(cfg, expected) {
		t.Fatal("example should match defaults plus explicit passwordless setup")
	}
	if err := os.WriteFile(configPath, exampleConfig, 0600); err != nil {
		t.Fatal(err)
	}
	liveConfig.Store(nil)
	LoadConfig()
	if !reflect.DeepEqual(*currentConfig(), expected) {
		t.Fatal("sample did not load as documented")
	}
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}
	if got := readTestConfig(t, configPath); !reflect.DeepEqual(got, expected) {
		t.Fatal("example did not round-trip")
	}
}

func TestHardwareSettingsRPC(t *testing.T) {
	useTestConfig(t, t.TempDir())
	call := func(method, params string) any {
		t.Helper()
		var values map[string]any
		if err := json.Unmarshal([]byte(params), &values); err != nil {
			t.Fatal(err)
		}
		v, err := callRPCHandler(zerolog.Nop(), rpcHandlers[method], values)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return v
	}
	call("setHostMetricsConfig", `{"settings":{"enabled":false,"transport":"tcp","listen_port":9200}}`)
	call("setVFDConfig", `{"vfdConfig":{"enabled":true,"device_path":"/dev/example","brightness":180,"theme":"mika"}}`)
	call("setVUConfig", `{"vuConfig":{"enabled":false,"dj_mode":true,"meters":[{"chip":"/sys/class/pwm/pwmchip4","channel":2,"source":"gpu_temp","mode":"full_range"},{"chip":"","channel":-1,"source":"net_tx","mode":"scale_100"}]}}`)
	call("setGPIOConfig", `{"gpioConfig":{"power":{"chip":"gpiochip1","line":17,"active_high":true},"reset":{"line":-1},"power_led":{"line":-1},"hdd_led":{"line":-1}}}`)
	call("setSensorConfig", `{"sensorConfig":{"env_chip":"case","temp_feature":"temp1","hum_feature":"hum1","soc_chip":"soc","soc_feature":"temp2"}}`)
	call("setKeyboardMacros", `{"params":{"macros":[{"id":"m","name":"Example","sort_order":2,"steps":[{"keys":["A"],"modifiers":[],"delay":100}]}]}}`)
	saved := readTestConfig(t, configPath)
	if saved.HostMetrics.Enabled || saved.HostMetrics.Transport != "tcp" || saved.HostMetrics.ListenPort != 9200 || !saved.needsHostMetrics() {
		t.Fatal("VFD overwrote receiver settings or failed to request metrics")
	}
	if saved.VFD.Brightness != 180 || saved.VFD.Theme != "mika" || saved.VFD.DevicePath != "/dev/example" || !saved.VU.DJMode || saved.VU.Meters[0].Source != "gpu_temp" || saved.VU.Meters[1].Source != "net_tx" {
		t.Fatal("lost display settings")
	}
	if saved.GPIO.Power.Line != 17 || !saved.GPIO.Power.ActiveHigh || saved.Sensors.TempFeature != "temp1" || saved.Keyboard.Macros[0].SortOrder != 2 {
		t.Fatal("lost hardware or macro settings")
	}
	liveConfig.Store(nil)
	LoadConfig()
	if !reflect.DeepEqual(*currentConfig(), saved) {
		t.Fatal("different settings after restart")
	}
	if call("getHostMetricsConfig", "{}") != saved.HostMetrics || call("getVFDConfig", "{}") != saved.VFD || call("getVUConfig", "{}") != saved.VU || call("getGPIOConfig", "{}") != saved.GPIO || call("getSensorConfig", "{}") != saved.Sensors {
		t.Fatal("RPC did not return the saved settings")
	}
	if _, err := callRPCHandler(zerolog.Nop(), rpcHandlers["setGPIOConfig"], map[string]any{"gpioConfig": map[string]any{"unrecognized": 1}}); err == nil || currentConfig().GPIO != saved.GPIO {
		t.Fatal("incompatible write erased current routes")
	}
}
