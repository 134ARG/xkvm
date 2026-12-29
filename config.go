package kvm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/134ARG/xkvm/internal/hostevents"
	"github.com/134ARG/xkvm/internal/logging"
	"github.com/134ARG/xkvm/internal/usbgadget"
	"github.com/134ARG/xkvm/internal/vfd"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// deprecated: Wake on LAN feature
type WakeOnLanDevice struct {
	Name       string `json:"name"`
	MacAddress string `json:"macAddress"`
}

// Constants for keyboard macro limits
const (
	MaxMacrosPerDevice = 25
	MaxStepsPerMacro   = 10
	MaxKeysPerStep     = 10
	MinStepDelay       = 50
	MaxStepDelay       = 2000
)

type KeyboardMacroStep struct {
	Keys      []string `json:"keys"`
	Modifiers []string `json:"modifiers"`
	Delay     int      `json:"delay"`
}

func (s *KeyboardMacroStep) Validate() error {
	if len(s.Keys) > MaxKeysPerStep {
		return fmt.Errorf("too many keys in step (max %d)", MaxKeysPerStep)
	}

	if s.Delay < MinStepDelay {
		s.Delay = MinStepDelay
	} else if s.Delay > MaxStepDelay {
		s.Delay = MaxStepDelay
	}

	return nil
}

type KeyboardMacro struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	Steps     []KeyboardMacroStep `json:"steps"`
	SortOrder int                 `json:"sortOrder,omitempty"`
}

func (m *KeyboardMacro) Validate() error {
	if m.Name == "" {
		return fmt.Errorf("macro name cannot be empty")
	}

	if len(m.Steps) == 0 {
		return fmt.Errorf("macro must have at least one step")
	}

	if len(m.Steps) > MaxStepsPerMacro {
		return fmt.Errorf("too many steps in macro (max %d)", MaxStepsPerMacro)
	}

	for i := range m.Steps {
		if err := m.Steps[i].Validate(); err != nil {
			return fmt.Errorf("invalid step %d: %w", i+1, err)
		}
	}

	return nil
}

type Config struct {
	HostEventLog hostevents.Config `json:"host_event_log"`
	videostream.Tuning
	PublicIPv4Endpoint    string            `json:"public_ipv4_endpoint"`
	PublicIPv6Endpoint    string            `json:"public_ipv6_endpoint"`
	JigglerEnabled        bool              `json:"jiggler_enabled"`
	JigglerConfig         JigglerConfig     `json:"jiggler_config"`
	AutoUpdateEnabled     bool              `json:"auto_update_enabled"`
	IncludePreRelease     bool              `json:"include_pre_release"`
	HashedPassword        string            `json:"hashed_password"`
	LocalAuthToken        string            `json:"local_auth_token"`
	LocalAuthMode         string            `json:"localAuthMode"` //TODO: fix it with migration
	LocalLoopbackOnly     bool              `json:"local_loopback_only"`
	WakeOnLanDevices      []WakeOnLanDevice `json:"wake_on_lan_devices"` //deprecated: Wake on LAN feature
	KeyboardMacros        []KeyboardMacro   `json:"keyboard_macros"`
	KeyboardLayout        string            `json:"keyboard_layout"`
	EdidString            string            `json:"hdmi_edid_string"`
	ActiveExtension       string            `json:"active_extension"`
	TLSMode               string            `json:"tls_mode"` // options: "self-signed", "user-defined", ""
	UsbConfig             usbgadget.Config  `json:"usb_config"`
	UsbDevices            usbgadget.Devices `json:"usb_devices"`
	DefaultLogLevel       string            `json:"default_log_level"`
	VideoSleepAfterSec    int               `json:"video_sleep_after_sec"`
	NativeMaxRestart      uint              `json:"native_max_restart_attempts"`
	GPIOPwrChip           string            `json:"gpio_pwr_chip"`
	GPIOPwrLine           int               `json:"gpio_pwr_line"`
	GPIOPwrActiveHigh     bool              `json:"gpio_pwr_active_high"`
	GPIORstChip           string            `json:"gpio_rst_chip"`
	GPIORstLine           int               `json:"gpio_rst_line"`
	GPIORstActiveHigh     bool              `json:"gpio_rst_active_high"`
	GPIOPwrLedChip        string            `json:"gpio_pwr_led_chip"`
	GPIOPwrLedLine        int               `json:"gpio_pwr_led_line"`
	GPIOPwrLedActiveHigh  bool              `json:"gpio_pwr_led_active_high"`
	GPIOHddLedChip        string            `json:"gpio_hdd_led_chip"`
	GPIOHddLedLine        int               `json:"gpio_hdd_led_line"`
	GPIOHddLedActiveHigh  bool              `json:"gpio_hdd_led_active_high"`
	SensorEnvChip         string            `json:"sensor_env_chip"`
	SensorTempFeature     string            `json:"sensor_temp_feature"`
	SensorHumFeature      string            `json:"sensor_hum_feature"`
	SensorSocChip         string            `json:"sensor_soc_chip"`
	SensorSocFeature      string            `json:"sensor_soc_feature"`
	HostMetricsEnabled    bool              `json:"host_metrics_enabled"`
	HostMetricsTransport  string            `json:"host_metrics_transport"`
	HostMetricsListenPort int               `json:"host_metrics_listen_port"`
	VFDEnabled            bool              `json:"vfd_enabled"`
	VFDDevicePath         string            `json:"vfd_device_path"`
	VFDTheme              string            `json:"vfd_theme"`
	VFDBrightness         int               `json:"vfd_brightness"`
	VU                    VUConfig          `json:"vu"`
	SerialPortPath        string            `json:"serial_port_path"`
}

var configPath = ConfigPath("kvm_config.json")

func getDefaultConfig() Config {
	return Config{
		HostEventLog:      hostevents.Defaults(),
		AutoUpdateEnabled: true,
		KeyboardMacros:    []KeyboardMacro{},
		KeyboardLayout:    "en-US",
		JigglerConfig: JigglerConfig{
			InactivityLimitSeconds: 60,
			JitterPercentage:       25,
			ScheduleCronTab:        "0 * * * * *",
			Timezone:               "UTC",
		},
		UsbConfig: usbgadget.Config{
			VendorId:     "0x1d6b",
			ProductId:    "0x0104",
			SerialNumber: GetDeviceID(),
			Manufacturer: "XKVM",
			Product:      "USB Emulation Device",
		},
		UsbDevices: usbgadget.Devices{
			AbsoluteMouse: true,
			RelativeMouse: true,
			Keyboard:      true,
			MassStorage:   true,
		},
		DefaultLogLevel:       "INFO",
		Tuning:                videostream.DefaultTuning(),
		GPIOPwrChip:           "",
		GPIOPwrLine:           -1,
		GPIOPwrActiveHigh:     true,
		GPIORstChip:           "",
		GPIORstLine:           -1,
		GPIORstActiveHigh:     true,
		GPIOPwrLedChip:        "",
		GPIOPwrLedLine:        -1,
		GPIOPwrLedActiveHigh:  false,
		GPIOHddLedChip:        "",
		GPIOHddLedLine:        -1,
		GPIOHddLedActiveHigh:  false,
		SensorEnvChip:         "sht4x-i2c-3-44",
		SensorTempFeature:     "temp1.temp1_input",
		SensorHumFeature:      "humidity1.humidity1_input",
		SensorSocChip:         "soc_thermal-virtual-0",
		SensorSocFeature:      "temp1.temp1_input",
		HostMetricsEnabled:    false,
		HostMetricsTransport:  hostMetricsUSB,
		HostMetricsListenPort: 9101,
		VFDEnabled:            false,
		VFDDevicePath:         "",
		VFDTheme:              "numeric",
		VFDBrightness:         vfd.DefaultBrightness,
		VU:                    defaultVUConfig(),
		SerialPortPath:        "",
	}
}

// Published snapshots are immutable. Writers serialize the entire read/edit/save
// cycle; readers (including the video and meter loops) never wait for disk I/O.
var (
	liveConfig    atomic.Pointer[Config]
	configWriteMu sync.Mutex
)

// currentConfig returns a read-only snapshot. Capture once per operation.
func currentConfig() *Config { return liveConfig.Load() }

func cloneMacros(macros []KeyboardMacro) []KeyboardMacro {
	result := slices.Clone(macros)
	for i := range result {
		steps := slices.Clone(result[i].Steps)
		for j := range steps {
			steps[j].Keys = slices.Clone(steps[j].Keys)
			steps[j].Modifiers = slices.Clone(steps[j].Modifiers)
		}
		result[i].Steps = steps
	}
	return result
}

func (c Config) clone() Config {
	if c.PlayoutMaxMS != nil {
		ms := *c.PlayoutMaxMS
		c.PlayoutMaxMS = &ms
	}
	c.KeyboardMacros = cloneMacros(c.KeyboardMacros)
	c.WakeOnLanDevices = slices.Clone(c.WakeOnLanDevices)
	return c
}

var (
	configSuccess = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "xkvm_config_last_reload_successful",
			Help: "The last configuration load succeeded",
		},
	)
	configSuccessTime = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "xkvm_config_last_reload_success_timestamp_seconds",
			Help: "Timestamp of last successful config load",
		},
	)
)

func LoadConfig() {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	if currentConfig() != nil {
		return
	}

	cfg := getDefaultConfig()
	data, err := os.ReadFile(configPath)
	switch {
	case os.IsNotExist(err):
		logger.Debug().Msg("no config file, using defaults")
	case err != nil:
		logger.Warn().Err(err).Msg("could not read config, using defaults")
		configSuccess.Set(0)
		liveConfig.Store(&cfg)
		return
	default:
		// Old installations without a transport must retain their USB layout.
		cfg.HostMetricsTransport = hostMetricsTCP
		if err := json.Unmarshal(data, &cfg); err != nil {
			logger.Warn().Err(err).Msg("config file JSON parsing failed")
			cfg = getDefaultConfig() // Discard even partially decoded nested fields.
			configSuccess.Set(0)
			liveConfig.Store(&cfg)
			return
		}
		if !vfd.ValidBrightness(cfg.VFDBrightness) {
			cfg.VFDBrightness = vfd.DefaultBrightness
		}
		if cfg.KeyboardMacros == nil {
			cfg.KeyboardMacros = []KeyboardMacro{}
		}
		if cfg.KeyboardLayout == "en_US" {
			cfg.KeyboardLayout = "en-US"
		}
		if err := cfg.Tuning.Validate(); err != nil {
			logger.Warn().Err(err).Msg("invalid video settings; using defaults")
			cfg.Tuning = videostream.DefaultTuning()
		}
		if err := cfg.HostEventLog.Validate(); err != nil {
			logger.Warn().Err(err).Msg("invalid host event retention; using default limits")
			enabled := cfg.HostEventLog.Enabled
			cfg.HostEventLog = hostevents.Defaults()
			cfg.HostEventLog.Enabled = enabled
		}
		if cfg.HostMetricsTransport != hostMetricsUSB {
			cfg.HostMetricsTransport = hostMetricsTCP
		}
		logging.GetRootLogger().UpdateLogLevel(cfg.DefaultLogLevel)
	}
	liveConfig.Store(&cfg)
	configSuccess.Set(1)
	configSuccessTime.SetToCurrentTime()
	logger.Info().Str("path", configPath).Msg("config loaded")
}

// edit owns a private copy for the duration of the call. Do not retain or
// mutate it after returning, or call another config writer from edit.
func updateConfig(edit func(*Config) error) error {
	return updateDeviceConfig(edit, nil)
}

// For device operations that can reject a setting, apply before publishing
// and restore the previous setting if persistence fails.
func updateDeviceConfig(edit func(*Config) error, apply func(*Config) error) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	previous := currentConfig()
	if previous == nil {
		return fmt.Errorf("configuration not loaded")
	}
	next := previous.clone()
	if err := edit(&next); err != nil {
		return err
	}
	if next.KeyboardLayout == "en_US" {
		next.KeyboardLayout = "en-US"
	}
	if err := commitConfig(configPath, &next, apply); err != nil {
		return err
	}
	liveConfig.Store(&next)
	return nil
}

func SaveConfig() error       { return saveConfig(configPath) }
func SaveBackupConfig() error { return saveConfig(configPath + ".bak") }

func saveConfig(path string) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	return commitConfig(path, currentConfig(), nil)
}

// The rename is the commit point. No failure before it may truncate the old
// file; a directory sync failure afterwards cannot undo the visible rename.
func commitConfig(path string, cfg *Config, apply func(*Config) error) error {
	if cfg == nil {
		return fmt.Errorf("configuration not loaded")
	}
	// Keep existing file permissions and replace a symlink's target rather
	// than the link itself. Never replace a device or a dangling link.
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		info, err = os.Stat(path)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil && !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular config file: %s", path)
	}

	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()

	file, err := os.CreateTemp(dir.Name(), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer func() {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
	}()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(cfg)
	if err == nil && info != nil {
		err = file.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Stage the complete file before touching the device. A USB rebuild can
	// fail halfway through; restore the hardware on either kind of failure.
	if apply != nil {
		err = apply(cfg)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		if apply != nil {
			if rollback := apply(currentConfig()); rollback != nil {
				return fmt.Errorf("%w; restore device: %v", err, rollback)
			}
		}
		return err
	}
	tmp = ""
	if err = dir.Sync(); err != nil {
		logger.Warn().Err(err).Str("path", path).Msg("config replaced but directory sync failed")
	}
	return nil
}

func (c *Config) sameAuth(other *Config) bool {
	return c.LocalAuthMode == other.LocalAuthMode && c.HashedPassword == other.HashedPassword && c.LocalAuthToken == other.LocalAuthToken
}

// Login rotates the in-memory session without forcing a config write.
func setLoginToken(previous *Config, token string) bool {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	next := *currentConfig()
	if !next.sameAuth(previous) {
		return false
	}
	next.LocalAuthToken = token
	liveConfig.Store(&next)
	return true
}
