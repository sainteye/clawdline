// Package cuadriver installs and talks to the pinned local computer-use driver.
// Callers own user authorization and auditing before each Call.
package cuadriver

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
)

const (
	MaxDownloadBytes = 64 << 20
	MaxExtractBytes  = 128 << 20
	MaxResponseBytes = 12 << 20
)

var (
	ErrDriverMissing         = errors.New("computer_driver_missing")
	ErrDriverIntegrityFailed = errors.New("computer_driver_integrity_failed")
	ErrPlatformUnsupported   = errors.New("computer_platform_unsupported")
	ErrDriverBusy            = errors.New("computer_driver_busy")
	ErrDriverUnavailable     = errors.New("computer_driver_unavailable")
	ErrDriverProtocol        = errors.New("computer_driver_protocol_error")
	ErrDriverRefused         = errors.New("computer_driver_refused")
	ErrToolNotOffered        = errors.New("computer_tool_not_offered")
	ErrDownloadTooLarge      = errors.New("computer_driver_download_too_large")
	ErrExtractTooLarge       = errors.New("computer_driver_extract_too_large")
)

//go:embed driver.json
var driverJSON []byte

//go:embed cua_tools.json
var toolCatalogJSON []byte

type releaseManifest struct {
	Version string                   `json:"version"`
	Tag     string                   `json:"tag"`
	Targets map[string]releaseTarget `json:"targets"`
}

type releaseTarget struct {
	Asset        string            `json:"asset"`
	SHA256       string            `json:"sha256"`
	Files        []string          `json:"files"`
	BinarySHA256 map[string]string `json:"binary_sha256"`
}

func pinnedRelease() releaseManifest {
	var manifest releaseManifest
	if err := json.Unmarshal(driverJSON, &manifest); err != nil {
		panic(fmt.Errorf("embedded cua-driver manifest: %w", err))
	}
	return manifest
}

func currentTarget() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64", "darwin/amd64":
		return "darwin"
	case "linux/amd64":
		return "linux-x86_64"
	case "linux/arm64":
		return "linux-arm64"
	case "windows/amd64":
		return "windows-x86_64"
	default:
		return ""
	}
}
