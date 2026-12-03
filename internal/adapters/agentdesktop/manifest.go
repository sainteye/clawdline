// Package agentdesktop installs, verifies and invokes the pinned local
// vercel-labs/agent-desktop CLI binary. Callers own authorization, policy,
// screen-lock checks and auditing.
package agentdesktop

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
)

const (
	// MaxStderrBytes caps captured stderr from one agent-desktop command.
	MaxStderrBytes = 64 << 10
)

var (
	ErrDriverMissing         = errors.New("computer_driver_missing")
	ErrDriverIntegrityFailed = errors.New("computer_driver_integrity_failed")
	ErrPlatformUnsupported   = errors.New("computer_platform_unsupported")
	ErrDriverBusy            = errors.New("computer_driver_busy")
	ErrDriverUnavailable     = errors.New("computer_driver_unavailable")
	ErrDriverProtocol        = errors.New("computer_driver_protocol_error")
	ErrNotDelivered          = errors.New("computer_driver_not_delivered")
)

//go:embed driver.json
var driverJSON []byte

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
		panic(fmt.Errorf("embedded agent-desktop manifest: %w", err))
	}
	return manifest
}

func currentTarget() string {
	key := runtime.GOOS + "-" + runtime.GOARCH
	if _, ok := pinnedRelease().Targets[key]; ok {
		return key
	}
	return ""
}
