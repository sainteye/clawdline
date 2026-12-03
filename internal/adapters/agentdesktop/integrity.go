package agentdesktop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type installedRecord struct {
	Version      string            `json:"version"`
	Tag          string            `json:"tag"`
	Target       string            `json:"target"`
	Asset        string            `json:"asset"`
	ArchiveHash  string            `json:"archive_sha256"`
	Files        []string          `json:"files"`
	BinarySHA256 map[string]string `json:"binary_sha256"`
}

func recordFor(m releaseManifest, key string, t releaseTarget) installedRecord {
	files := append([]string{}, t.Files...)
	hashes := make(map[string]string, len(t.BinarySHA256))
	for k, v := range t.BinarySHA256 {
		hashes[k] = v
	}
	return installedRecord{
		Version:      m.Version,
		Tag:          m.Tag,
		Target:       key,
		Asset:        t.Asset,
		ArchiveHash:  t.SHA256,
		Files:        files,
		BinarySHA256: hashes,
	}
}

// Installed reports whether the pinned binary and receipt exist on disk
// without starting the executable.
func Installed(stateDir string) bool {
	return installedFor(stateDir, pinnedRelease(), currentTarget())
}

func installedFor(stateDir string, manifest releaseManifest, key string) bool {
	if stateDir == "" || key == "" {
		return false
	}
	target, ok := manifest.Targets[key]
	if !ok || len(target.Files) == 0 {
		return false
	}
	bin := filepath.Join(stateDir, driverBinDirName)
	if _, err := os.Stat(filepath.Join(bin, installedRecordName)); err != nil {
		return false
	}
	for _, name := range target.Files {
		info, err := os.Stat(filepath.Join(bin, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Verify checks the installed receipt and every pinned binary's SHA-256 digest,
// returning the absolute path of the agent-desktop executable.
func Verify(stateDir string) (string, error) {
	return verifyFor(stateDir, pinnedRelease(), currentTarget())
}

func verifyFor(stateDir string, manifest releaseManifest, key string) (string, error) {
	target, ok := manifest.Targets[key]
	if !ok {
		return "", ErrPlatformUnsupported
	}
	if stateDir == "" {
		return "", ErrDriverMissing
	}
	bin := filepath.Join(stateDir, driverBinDirName)
	raw, err := os.ReadFile(filepath.Join(bin, installedRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrDriverMissing
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDriverIntegrityFailed, err)
	}
	var rec installedRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return "", fmt.Errorf("%w: unreadable install receipt", ErrDriverIntegrityFailed)
	}
	if rec.Version != manifest.Version || rec.Target != key || rec.ArchiveHash != target.SHA256 {
		return "", fmt.Errorf("%w: installed version does not match pinned release", ErrDriverIntegrityFailed)
	}
	for _, name := range target.Files {
		want := target.BinarySHA256[name]
		got, err := fileSHA256(filepath.Join(bin, name))
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrDriverMissing
		}
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrDriverIntegrityFailed, err)
		}
		if got != want {
			return "", fmt.Errorf("%w: digest mismatch for %s", ErrDriverIntegrityFailed, name)
		}
	}
	return filepath.Join(bin, target.Files[0]), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
