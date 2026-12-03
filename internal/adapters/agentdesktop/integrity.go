package agentdesktop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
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
	if info, err := os.Lstat(filepath.Join(bin, installedRecordName)); err != nil || !info.Mode().IsRegular() {
		return false
	}
	for _, name := range target.Files {
		info, err := os.Lstat(filepath.Join(bin, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Verify checks directory trust, the installed receipt, and every pinned
// binary's SHA-256 digest before returning the resolved executable path.
func Verify(stateDir string) (string, error) {
	return verifyFor(stateDir, pinnedRelease(), currentTarget())
}

func verifyFor(stateDir string, manifest releaseManifest, key string) (string, error) {
	target, ok := manifest.Targets[key]
	if !ok {
		return "", ErrPlatformUnsupported
	}
	if stateDir == "" || len(target.Files) == 0 {
		return "", ErrDriverMissing
	}
	bin := filepath.Join(stateDir, driverBinDirName)
	primary := filepath.Join(bin, target.Files[0])
	if _, err := os.Lstat(primary); errors.Is(err, os.ErrNotExist) {
		if _, rerr := os.Lstat(filepath.Join(bin, installedRecordName)); !errors.Is(rerr, os.ErrNotExist) {
			return "", fmt.Errorf("%w: installed executable is missing", ErrDriverIntegrityFailed)
		}
		return "", ErrDriverMissing
	} else if err != nil {
		return "", fmt.Errorf("%w: inspect executable: %v", ErrDriverIntegrityFailed, err)
	}

	root, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return "", fmt.Errorf("%w: resolve binary directory: %v", ErrDriverIntegrityFailed, err)
	}
	if err := verifyDirectory(bin, false); err != nil {
		return "", fmt.Errorf("%w: binary directory: %v", ErrDriverIntegrityFailed, err)
	}

	expected := recordFor(manifest, key, target)
	if err := verifyRecord(root, expected); err != nil {
		return "", err
	}

	var executable string
	for _, name := range target.Files {
		p, f, err := openTrustedFile(root, name, true)
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: missing companion %s", ErrDriverIntegrityFailed, name)
		}
		if err != nil {
			return "", fmt.Errorf("%w: %s: %v", ErrDriverIntegrityFailed, name, err)
		}
		got, hashErr := hashBounded(f)
		f.Close()
		if hashErr != nil {
			return "", fmt.Errorf("%w: %s: %v", ErrDriverIntegrityFailed, name, hashErr)
		}
		if got != expected.BinarySHA256[name] || got == "" {
			return "", fmt.Errorf("%w: digest mismatch for %s", ErrDriverIntegrityFailed, name)
		}
		if executable == "" {
			executable = p
		}
	}
	return executable, nil
}

func verifyRecord(root string, expected installedRecord) error {
	_, f, err := openTrustedFile(root, installedRecordName, false)
	if errors.Is(err, os.ErrNotExist) {
		return ErrDriverMissing
	}
	if err != nil {
		return fmt.Errorf("%w: installation receipt: %v", ErrDriverIntegrityFailed, err)
	}
	defer f.Close()
	// The pinned receipt holds fixed-size metadata and at most two hashes.
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var rec installedRecord
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &rec) != nil ||
		rec.Version != expected.Version || rec.Tag != expected.Tag ||
		rec.Target != expected.Target || rec.Asset != expected.Asset ||
		rec.ArchiveHash != expected.ArchiveHash ||
		!slices.Equal(rec.Files, expected.Files) ||
		!maps.Equal(rec.BinarySHA256, expected.BinarySHA256) {
		return fmt.Errorf("%w: installation receipt does not match pinned release", ErrDriverIntegrityFailed)
	}
	return nil
}

func openTrustedFile(root, name string, executable bool) (string, *os.File, error) {
	dest, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(root, dest)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, errors.New("symlink escapes the binary directory")
	}
	if rel != name {
		return "", nil, errors.New("driver files must occupy their pinned paths")
	}
	info, err := os.Lstat(dest)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, errors.New("driver file is not regular")
	}
	f, err := os.Open(dest)
	if err != nil {
		return "", nil, err
	}
	actual, err := f.Stat()
	switch {
	case err != nil:
	case !os.SameFile(info, actual):
		err = errors.New("driver file changed while opening")
	default:
		err = verifyFileTrust(f, actual, executable, false)
	}
	if err != nil {
		f.Close()
		return "", nil, err
	}
	return dest, f, nil
}

func hashBounded(r io.Reader) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, cuadriver.MaxExtractBytes+1))
	if err != nil {
		return "", err
	}
	if n > cuadriver.MaxExtractBytes {
		return "", fmt.Errorf("%w: binary exceeds extract bound", ErrDriverIntegrityFailed)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
