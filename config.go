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
	SortOrder int                 `json:"sort_order"`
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

type AuthConfig struct {
	Mode           string `json:"mode"`
	HashedPassword string `json:"hashed_password,omitempty"`
	Token          string `json:"token,omitempty"`
}

type WebConfig struct {
	LoopbackOnly       bool   `json:"loopback_only"`
	TLSMode            string `json:"tls_mode"`
	PublicIPv4Endpoint string `json:"public_ipv4_endpoint"`
	PublicIPv6Endpoint string `json:"public_ipv6_endpoint"`
}

type VideoConfig struct {
	videostream.Tuning
	EDID string `json:"edid"`
}

type USBConfig struct {
	Identity usbgadget.Config  `json:"identity"`
	Devices  usbgadget.Devices `json:"devices"`
}

type KeyboardConfig struct {
	Layout string          `json:"layout"`
	Macros []KeyboardMacro `json:"macros"`
}

type SerialConfig struct {
	PortPath string `json:"port_path"`
}

type Config struct {
	Auth             AuthConfig        `json:"auth"`
	Web              WebConfig         `json:"web"`
	Video            VideoConfig       `json:"video"`
	USB              USBConfig         `json:"usb"`
	Keyboard         KeyboardConfig    `json:"keyboard"`
	Jiggler          JigglerConfig     `json:"jiggler"`
	GPIO             GPIOConfig        `json:"gpio"`
	Sensors          SensorConfig      `json:"sensors"`
	HostMetrics      HostMetricsConfig `json:"host_metrics"`
	HostEventLog     hostevents.Config `json:"host_event_log"`
	VFD              VFDConfig         `json:"vfd"`
	VU               VUConfig          `json:"vu"`
	Serial           SerialConfig      `json:"serial"`
	DefaultLogLevel  string            `json:"default_log_level"`
	NativeMaxRestart uint              `json:"native_max_restart_attempts"`
}

var configPath = ConfigPath("kvm_config.json")

func getDefaultConfig() Config {
	return Config{
		Video: VideoConfig{Tuning: videostream.DefaultTuning()},
		USB: USBConfig{
			Identity: usbgadget.Config{
				VendorId: "0x1d6b", ProductId: "0x0104", SerialNumber: GetDeviceID(),
				Manufacturer: "XKVM", Product: "USB Emulation Device",
			},
			Devices: usbgadget.Devices{AbsoluteMouse: true, RelativeMouse: true, Keyboard: true, MassStorage: true},
		},
		Keyboard: KeyboardConfig{Layout: "en-US", Macros: []KeyboardMacro{}},
		Jiggler: JigglerConfig{
			InactivityLimitSeconds: 60, JitterPercentage: 25, ScheduleCronTab: "0 * * * * *", Timezone: "UTC",
		},
		GPIO: GPIOConfig{
			Power:    GPIOLine{Line: -1, ActiveHigh: true},
			Reset:    GPIOLine{Line: -1, ActiveHigh: true},
			PowerLED: GPIOLine{Line: -1},
			HDDLED:   GPIOLine{Line: -1},
		},
		Sensors: SensorConfig{
			EnvChip: "sht4x-i2c-3-44", TempFeature: "temp1.temp1_input", HumFeature: "humidity1.humidity1_input",
			SocChip: "soc_thermal-virtual-0", SocFeature: "temp1.temp1_input",
		},
		HostMetrics:     HostMetricsConfig{Transport: hostMetricsUSB, ListenPort: 9101},
		HostEventLog:    hostevents.Defaults(),
		VFD:             VFDConfig{Theme: "numeric", Brightness: vfd.DefaultBrightness},
		VU:              defaultVUConfig(),
		DefaultLogLevel: "INFO",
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
	if c.Video.PlayoutMaxMS != nil {
		ms := *c.Video.PlayoutMaxMS
		c.Video.PlayoutMaxMS = &ms
	}
	c.Keyboard.Macros = cloneMacros(c.Keyboard.Macros)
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
		err = nil // first start
	case err != nil:
		logger.Warn().Err(err).Msg("could not read config, using defaults")
	default:
		// Never energize default PWM routes from an enabled flag alone.
		cfg.VU = VUConfig{}
		if err = json.Unmarshal(data, &cfg); err != nil {
			logger.Warn().Err(err).Msg("config file JSON parsing failed")
			cfg = getDefaultConfig() // Discard even partially decoded nested fields.
			break
		}
		if !vfd.ValidBrightness(cfg.VFD.Brightness) {
			cfg.VFD.Brightness = vfd.DefaultBrightness
		}
		if cfg.Keyboard.Macros == nil {
			cfg.Keyboard.Macros = []KeyboardMacro{}
		}
		if cfg.VU.Meters == (VUMeters{}) {
			cfg.VU = defaultVUConfig()
		} else if err := validateVURoutes(cfg.VU); err != nil {
			logger.Warn().Err(err).Msg("invalid VU routes; disabling outputs")
			cfg.VU = defaultVUConfig()
		}
		if err := cfg.Video.Validate(); err != nil {
			logger.Warn().Err(err).Msg("invalid video settings; using defaults")
			cfg.Video.Tuning = videostream.DefaultTuning()
		}
		if err := cfg.HostEventLog.Validate(); err != nil {
			logger.Warn().Err(err).Msg("invalid host event retention; using default limits")
			enabled := cfg.HostEventLog.Enabled
			cfg.HostEventLog = hostevents.Defaults()
			cfg.HostEventLog.Enabled = enabled
		}
		if err := cfg.HostMetrics.Validate(); err != nil {
			logger.Warn().Err(err).Msg("invalid metrics receiver; using defaults")
			cfg.HostMetrics = getDefaultConfig().HostMetrics
		}
	}
	logging.GetRootLogger().UpdateLogLevel(cfg.DefaultLogLevel)
	liveConfig.Store(&cfg)
	if err != nil {
		configSuccess.Set(0)
		return
	}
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

// Login rotates the in-memory session without forcing a config write.
func setLoginToken(previous *Config, token string) bool {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	next := *currentConfig()
	if next.Auth != previous.Auth {
		return false
	}
	next.Auth.Token = token
	liveConfig.Store(&next)
	return true
}

func rpcResetConfig() error {
	usbLifecycle.Lock()
	defer usbLifecycle.Unlock()
	defaults := getDefaultConfig()
	edit := func(c *Config) error { *c = defaults; return nil }
	var err error
	if gadget == nil || currentConfig().USB == defaults.USB {
		if gadget != nil {
			if err := gadget.CheckUnmounted(); err != nil {
				return err
			}
		}
		err = updateConfig(edit)
	} else {
		err = commitUSB(defaults.USB, edit)
	}
	if err != nil {
		return fmt.Errorf("failed to reset config: %w", err)
	}

	logger.Info().Msg("Configuration reset to default")
	return nil
}

func rpcGetLocalLoopbackOnly() bool { return currentConfig().Web.LoopbackOnly }

func rpcSetLocalLoopbackOnly(enabled bool) error {
	return updateConfig(func(c *Config) error {
		c.Web.LoopbackOnly = enabled
		return nil
	})
}
