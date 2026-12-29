package kvm

import (
	"fmt"

	"github.com/Masterminds/semver/v3"
)

var builtAppVersion = "0.2.6"

// GetBuiltAppVersion returns the built-in app version
func GetBuiltAppVersion() string {
	return builtAppVersion
}

// GetLocalVersion returns the local version of the system and app
func GetLocalVersion() (systemVersion *semver.Version, appVersion *semver.Version, err error) {
	appVersion, err = semver.NewVersion(builtAppVersion)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid built-in app version: %w", err)
	}

	return nil, appVersion, nil
}

type localVersionResponse struct {
	AppVersion    string `json:"appVersion"`
	SystemVersion string `json:"systemVersion"`
}

func rpcGetLocalVersion() (*localVersionResponse, error) {
	systemVersion, appVersion, err := GetLocalVersion()
	if err != nil {
		return nil, fmt.Errorf("error getting local version: %w", err)
	}

	systemVersionStr := ""
	if systemVersion != nil {
		systemVersionStr = systemVersion.String()
	}

	appVersionStr := ""
	if appVersion != nil {
		appVersionStr = appVersion.String()
	}

	return &localVersionResponse{
		AppVersion:    appVersionStr,
		SystemVersion: systemVersionStr,
	}, nil
}
