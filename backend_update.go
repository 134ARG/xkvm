package kvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/134ARG/xkvm/internal/debupdate"
	"github.com/Masterminds/semver/v3"
)

const (
	githubOwner       = "134ARG"
	githubRepo        = "xkvm"
	latestReleaseURL  = "https://api.github.com/repos/" + githubOwner + "/" + githubRepo + "/releases/latest"
	debInstallDir     = "/usr/lib/xkvm"
	selfUpdateScript  = "/usr/lib/xkvm/xkvm-self-update.sh"
	updateDebPath     = "/var/lib/xkvm/xkvm_update.deb"
	updateSystemdUnit = "xkvm-self-update"
)

type githubRelease struct {
	TagName string            `json:"tag_name"`
	HTMLURL string            `json:"html_url"`
	Body    string            `json:"body"`
	Assets  []debupdate.Asset `json:"assets"`
}

// BackendUpdateInfo is returned to the UI for the version/update section.
type BackendUpdateInfo struct {
	asset           debupdate.Asset
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	ReleaseNotes    string `json:"releaseNotes"`
	ReleaseURL      string `json:"releaseUrl"`
	DebURL          string `json:"debUrl"`
	CanAutoUpdate   bool   `json:"canAutoUpdate"`
}

// getLatestRelease fetches the latest GitHub release metadata.
func getLatestRelease(ctx context.Context) (*githubRelease, error) {
	client := &http.Client{Timeout: 30 * time.Second}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("error building release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error fetching latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status fetching latest release: %s", resp.Status)
	}

	var release githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, fmt.Errorf("error decoding latest release: %w", err)
	}

	return &release, nil
}

// detectDebInstall reports whether the backend was installed from the Debian
// package and can therefore self-update.
func detectDebInstall() bool {
	exe, err := os.Executable()
	if err != nil || !strings.HasPrefix(exe, debInstallDir) {
		return false
	}
	if err := exec.Command("dpkg-query", "-W", "-f=${Version}", "xkvm").Run(); err != nil {
		return false
	}
	return true
}

// findDebAsset returns the arm64 .deb asset, if present.
func findDebAsset(release *githubRelease) debupdate.Asset {
	for _, asset := range release.Assets {
		if strings.HasPrefix(asset.Name, "xkvm_") && strings.HasSuffix(asset.Name, "_arm64.deb") {
			return asset
		}
	}
	return debupdate.Asset{}
}

func rpcCheckBackendUpdate() (*BackendUpdateInfo, error) {
	return checkBackendUpdate(context.Background())
}

func checkBackendUpdate(ctx context.Context) (*BackendUpdateInfo, error) {
	current := GetBuiltAppVersion()

	release, err := getLatestRelease(ctx)
	if err != nil {
		return nil, fmt.Errorf("error checking for backend update: %w", err)
	}

	latest := strings.TrimPrefix(release.TagName, "v")

	currentVer, err := semver.NewVersion(current)
	if err != nil {
		return nil, fmt.Errorf("invalid current version %q: %w", current, err)
	}
	latestVer, err := semver.NewVersion(latest)
	if err != nil {
		return nil, fmt.Errorf("invalid latest version %q: %w", latest, err)
	}

	asset := findDebAsset(release)

	return &BackendUpdateInfo{
		CurrentVersion:  current,
		LatestVersion:   latest,
		UpdateAvailable: latestVer.GreaterThan(currentVer),
		ReleaseNotes:    release.Body,
		ReleaseURL:      release.HTMLURL,
		DebURL:          asset.URL,
		asset:           asset,
		CanAutoUpdate:   asset.Valid() && detectDebInstall(),
	}, nil
}

// A task belongs to the device, not the WebRTC session that started it.
// Reconnected clients can read the snapshot without contacting GitHub.
type backendUpdateStatus struct {
	Phase      string `json:"phase"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Attempt    int    `json:"attempt"`
}

type backendUpdater struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	status backendUpdateStatus
}

var updater backendUpdater

func (u *backendUpdater) begin() (context.Context, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cancel != nil {
		return nil, errors.New("a backend update is already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.status = backendUpdateStatus{Phase: "checking"}
	return ctx, nil
}

func (u *backendUpdater) snapshot() backendUpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *backendUpdater) cancelDownload() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cancel != nil && u.status.Phase != "installing" {
		u.cancel()
	}
}

// Serialize the last cancellation check with entering the installer.
func (u *backendUpdater) publish(ctx context.Context, s backendUpdateStatus) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	u.status = s
	return nil
}

func (u *backendUpdater) finish() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.cancel()
	u.cancel = nil
	u.status = backendUpdateStatus{}
}

func rpcGetBackendUpdateStatus() backendUpdateStatus { return updater.snapshot() }

func rpcCancelBackendUpdate() error {
	updater.cancelDownload()
	return nil
}

func rpcTryUpdateBackend() error {
	if !detectDebInstall() {
		return errors.New("backend auto-update is only supported for Debian package installs")
	}
	ctx, err := updater.begin()
	if err != nil {
		return err
	}
	go updater.run(ctx)
	return nil
}

func (u *backendUpdater) run(ctx context.Context) {
	defer u.finish()
	emit := func(event string, params any) { writeJSONRPCEvent(event, params, getCurrentSession()) }
	fail := func(phase string, err error) {
		if ctx.Err() != nil {
			logger.Info().Msg("backend update canceled")
			emit("backendUpdateCanceled", nil)
			return
		}
		logger.Error().Err(err).Str("phase", phase).Msg("backend update failed")
		emit("backendUpdateFailed", map[string]string{"phase": phase, "error": err.Error()})
	}

	emit("backendUpdateProgress", u.snapshot())
	info, err := checkBackendUpdate(ctx)
	if err != nil {
		fail("checking", err)
		return
	}
	if !info.UpdateAvailable || !info.CanAutoUpdate {
		fail("checking", errors.New("no newer installable arm64 Debian release with size and SHA-256"))
		return
	}

	asset := info.asset
	logger.Info().Str("version", info.LatestVersion).Msg("downloading backend update")
	err = asset.Download(ctx, updateDebPath, func(n int64, attempt int) {
		s := backendUpdateStatus{Phase: "downloading", Downloaded: n, Total: asset.Size, Attempt: attempt}
		if u.publish(ctx, s) == nil {
			emit("backendUpdateProgress", s)
		}
	})
	if err != nil {
		if errors.Is(err, debupdate.ErrIntegrity) {
			fail("verifying", err)
		} else {
			fail("downloading", err)
		}
		return
	}

	verifying := backendUpdateStatus{Phase: "verifying", Downloaded: asset.Size, Total: asset.Size}
	if err = u.publish(ctx, verifying); err == nil {
		emit("backendUpdateProgress", verifying)
		err = debupdate.VerifyPackage(ctx, updateDebPath, info.LatestVersion)
	}
	if err != nil {
		fail("verifying", err)
		return
	}
	if err = u.publish(ctx, backendUpdateStatus{Phase: "installing"}); err != nil {
		fail("verifying", err)
		return
	}
	emit("backendUpdateInstalling", nil)
	// The transient unit survives XKVM restarting. Wait in this goroutine to
	// retain the busy guard and report dpkg failures if the service stays up.
	cmd := exec.Command("systemd-run", "--wait", "--collect", "--unit="+updateSystemdUnit, selfUpdateScript, updateDebPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		if installerRestartedService(err, info.LatestVersion) {
			logger.Info().Str("version", info.LatestVersion).Msg("backend installed; update waiter stopped during restart")
			return
		}
		fail("installing", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out))))
	}
}

// systemd stops the old service's entire control group, including systemd-run
// --wait, but not the separate installer unit. Only suppress that SIGTERM if
// dpkg has already finished configuring the exact target package.
func installerRestartedService(err error, version string) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, queryErr := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${db:Status-Status} ${Version} ${Architecture}", "xkvm").Output()
	return queryErr == nil && strings.TrimSpace(string(out)) == "installed "+debupdate.PackageVersion(version)+" arm64"
}
