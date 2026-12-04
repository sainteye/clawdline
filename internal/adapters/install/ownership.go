package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// OwnershipFile lives inside the Clawdline state directory and records external
// artifacts that Clawdline itself created (such as a downloaded Whisper model
// or an external Chrome NativeMessaging host manifest) along with their SHA-256
// digest at creation time.
const OwnershipFile = "install-ownership.json"

// OwnershipManifestBytesLimit caps how many bytes ReadOwnershipManifest reads
// from <stateDir>/install-ownership.json: 1 MiB.
const OwnershipManifestBytesLimit = 1 << 20

// ExternalArtifactKind identifies a category of file outside the state directory.
type ExternalArtifactKind string

const (
	ArtifactWhisperModel    ExternalArtifactKind = "whisper_model"
	ArtifactNativeMessaging ExternalArtifactKind = "native_messaging_manifest"
)

// OwnershipRecord proves that Clawdline wrote a specific regular file with the
// recorded digest.
type OwnershipRecord struct {
	Kind        ExternalArtifactKind `json:"kind"`
	Path        string               `json:"path"`
	SHA256      string               `json:"sha256"`
	InstalledAt int64                `json:"installed_at"`
}

// OwnershipManifest is the on-disk schema for install-ownership.json.
type OwnershipManifest struct {
	Version int               `json:"version"`
	Records []OwnershipRecord `json:"records"`
}

// PurgeArtifact is one external artifact discovered during --uninstall --purge.
type PurgeArtifact struct {
	Kind   ExternalArtifactKind
	Path   string
	Reason string
}

// PurgePlan separates Clawdline-exclusive external artifacts with verified
// ownership proof from shared, modified, unrecorded, or out-of-policy files
// that stay for manual review.
type PurgePlan struct {
	AutoRemove         []PurgeArtifact
	ManualReview       []PurgeArtifact
	ManifestUnreadable bool
}

var ownershipMu sync.Mutex

// RecordExternalArtifact atomically records or updates an external artifact in
// <stateDir>/install-ownership.json using os.OpenRoot so symlinks inside
// stateDir cannot redirect manifest writes. Only allowed kinds and locations
// outside stateDir are accepted.
func RecordExternalArtifact(stateDir string, kind ExternalArtifactKind, artifactPath, sha256Hex string) error {
	if stateDir == "" || artifactPath == "" {
		return errors.New("state directory and artifact path are required")
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return err
	}
	cleanState := filepath.Clean(absState)
	cleanPath := filepath.Clean(artifactPath)
	if !filepath.IsAbs(cleanPath) {
		return errors.New("artifact path must be absolute")
	}
	if isUnderDir(cleanPath, cleanState) {
		return errors.New("external artifact path must be outside state directory")
	}
	if !artifactPathAllowedByKind(kind, cleanPath, "") {
		return fmt.Errorf("artifact %q is not an allowed location for kind %q", cleanPath, kind)
	}
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !isHexSHA256(digest) {
		return errors.New("artifact sha256 must be 64 hex characters")
	}
	if err := os.MkdirAll(cleanState, 0o700); err != nil {
		return err
	}

	ownershipMu.Lock()
	defer ownershipMu.Unlock()

	manifest, err := readOwnershipManifestLocked(cleanState)
	if err != nil {
		return err
	}
	manifest.Version = 1
	rec := OwnershipRecord{
		Kind:        kind,
		Path:        cleanPath,
		SHA256:      digest,
		InstalledAt: time.Now().Unix(),
	}
	replaced := false
	for i := range manifest.Records {
		if filepath.Clean(manifest.Records[i].Path) == cleanPath {
			manifest.Records[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		manifest.Records = append(manifest.Records, rec)
	}
	sort.Slice(manifest.Records, func(i, j int) bool {
		return manifest.Records[i].Path < manifest.Records[j].Path
	})

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	root, err := os.OpenRoot(cleanState)
	if err != nil {
		return err
	}
	defer root.Close()

	tmpName := fmt.Sprintf(".%s.%d.tmp", OwnershipFile, time.Now().UnixNano())
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := root.Rename(tmpName, OwnershipFile); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	return nil
}

// ReadOwnershipManifest reads <stateDir>/install-ownership.json via os.OpenRoot
// with a bounded regular-file read. A missing file returns an empty manifest and
// nil error; unsupported versions or corrupt JSON return an error.
func ReadOwnershipManifest(stateDir string) (OwnershipManifest, error) {
	ownershipMu.Lock()
	defer ownershipMu.Unlock()
	return readOwnershipManifestLocked(stateDir)
}

func readOwnershipManifestLocked(stateDir string) (OwnershipManifest, error) {
	if stateDir == "" {
		return OwnershipManifest{Version: 1}, nil
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return OwnershipManifest{}, err
	}
	root, err := os.OpenRoot(filepath.Clean(absState))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OwnershipManifest{Version: 1}, nil
		}
		return OwnershipManifest{}, err
	}
	defer root.Close()

	lstat, err := root.Lstat(OwnershipFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OwnershipManifest{Version: 1}, nil
		}
		return OwnershipManifest{}, err
	}
	if !lstat.Mode().IsRegular() {
		return OwnershipManifest{}, errors.New("install-ownership.json is not a regular file")
	}
	f, err := root.Open(OwnershipFile)
	if err != nil {
		return OwnershipManifest{}, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil || !fstat.Mode().IsRegular() || !os.SameFile(lstat, fstat) {
		return OwnershipManifest{}, errors.New("install-ownership.json changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, OwnershipManifestBytesLimit+1))
	if err != nil {
		return OwnershipManifest{}, err
	}
	if len(data) > OwnershipManifestBytesLimit {
		return OwnershipManifest{}, errors.New("install-ownership.json exceeds size limit")
	}
	var m OwnershipManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return OwnershipManifest{}, err
	}
	if m.Version != 1 {
		return OwnershipManifest{}, fmt.Errorf("unsupported install-ownership.json version %d", m.Version)
	}
	return m, nil
}

// HasMatchingOwnedRecord reports whether stateDir's ownership manifest records
// path with a regular file on disk whose current SHA-256 matches the record.
func HasMatchingOwnedRecord(stateDir, artifactPath string) bool {
	if stateDir == "" || artifactPath == "" {
		return false
	}
	manifest, err := ReadOwnershipManifest(stateDir)
	if err != nil {
		return false
	}
	cleanTarget := filepath.Clean(artifactPath)
	for _, rec := range manifest.Records {
		if filepath.Clean(rec.Path) != cleanTarget {
			continue
		}
		matched, nonReg, exists, verifyErr := VerifyRegularFileSHA256(cleanTarget, rec.SHA256)
		return verifyErr == nil && exists && !nonReg && matched
	}
	return false
}

// VerifyRegularFileSHA256 verifies path inside its pinned parent os.Root so
// leaf symlinks cannot be followed and ensures the opened file handle matches
// the Lstat identity before hashing.
func VerifyRegularFileSHA256(path, expectedHex string) (matched bool, nonRegular bool, exists bool, err error) {
	cleanPath := filepath.Clean(path)
	if !filepath.IsAbs(cleanPath) {
		return false, false, false, errors.New("path must be absolute")
	}
	parent := filepath.Dir(cleanPath)
	base := filepath.Base(cleanPath)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return false, true, true, nil
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, false, false, nil
		}
		return false, false, true, err
	}
	defer root.Close()
	return verifyInRootSHA256(root, base, expectedHex)
}

func verifyInRootSHA256(root *os.Root, base, expectedHex string) (matched bool, nonRegular bool, exists bool, err error) {
	lstat, err := root.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, false, false, nil
		}
		return false, false, true, err
	}
	if !lstat.Mode().IsRegular() {
		return false, true, true, nil
	}
	f, err := root.Open(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, false, false, nil
		}
		return false, false, true, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil {
		return false, false, true, err
	}
	if !fstat.Mode().IsRegular() || !os.SameFile(lstat, fstat) {
		return false, true, true, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, false, true, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	return strings.EqualFold(got, strings.TrimSpace(expectedHex)), false, true, nil
}

// SHA256Bytes returns the lowercase hex SHA-256 digest of b.
func SHA256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ClassifyPurgeArtifacts inspects recorded ownership entries and known shared
// external artifact locations. Only Clawdline-exclusive Chrome NativeMessaging
// manifests in an allowed NativeMessagingHosts location with a verified SHA-256
// qualify for AutoRemove; shared ~/.cache/whisper models, modified/unrecorded
// files, symlinks, and out-of-policy entries always stay in ManualReview.
// Repository .codegraph/ directories are never inspected or touched.
func ClassifyPurgeArtifacts(stateDir, homeDir, goos string, getenv func(string) string) PurgePlan {
	if getenv == nil {
		getenv = os.Getenv
	}
	var plan PurgePlan
	seen := map[string]bool{}
	cleanState := ""
	if stateDir != "" {
		if absState, err := filepath.Abs(stateDir); err == nil {
			cleanState = filepath.Clean(absState)
		} else {
			cleanState = filepath.Clean(stateDir)
		}
	}

	manifest, err := ReadOwnershipManifest(stateDir)
	if err != nil {
		plan.ManifestUnreadable = true
	} else {
		for _, rec := range manifest.Records {
			p := filepath.Clean(rec.Path)
			if !filepath.IsAbs(p) || isUnderDir(p, cleanState) || seen[p] {
				continue
			}
			seen[p] = true
			if !artifactPathAllowedByKind(rec.Kind, p, homeDir) {
				if _, statErr := os.Lstat(p); statErr == nil {
					plan.ManualReview = append(plan.ManualReview, PurgeArtifact{
						Kind:   rec.Kind,
						Path:   p,
						Reason: "unexpected_location",
					})
				}
				continue
			}
			matched, nonReg, exists, verifyErr := VerifyRegularFileSHA256(p, rec.SHA256)
			if !exists {
				continue
			}
			switch {
			case verifyErr != nil:
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "unreadable"})
			case nonReg:
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "symlink_or_non_regular"})
			case matched && rec.Kind == ArtifactWhisperModel:
				// ~/.cache/whisper is a shared cache across tools; even when
				// Clawdline downloaded the model, surface it for manual review.
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{
					Kind:   rec.Kind,
					Path:   p,
					Reason: "downloaded_by_clawdline_shared_cache",
				})
			case matched && rec.Kind == ArtifactNativeMessaging:
				plan.AutoRemove = append(plan.AutoRemove, PurgeArtifact{
					Kind:   rec.Kind,
					Path:   p,
					Reason: "ownership_verified",
				})
			default:
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "content_modified"})
			}
		}
	}

	// Discover unrecorded Whisper models under ~/.cache/whisper/*.bin (non-recursive).
	if homeDir != "" {
		whisperDir := filepath.Join(homeDir, ".cache", "whisper")
		if entries, err := os.ReadDir(whisperDir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".bin") {
					continue
				}
				p := filepath.Clean(filepath.Join(whisperDir, e.Name()))
				if seen[p] {
					continue
				}
				seen[p] = true
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{
					Kind:   ArtifactWhisperModel,
					Path:   p,
					Reason: "not_recorded_by_clawdline",
				})
			}
		}
	}

	// Discover unrecorded user Chrome NativeMessaging manifest for Clawdline.
	if chromeHost := externalChromeHostManifestPath(goos, homeDir, getenv); chromeHost != "" {
		p := filepath.Clean(chromeHost)
		if !seen[p] && !isUnderDir(p, cleanState) {
			if _, err := os.Lstat(p); err == nil {
				seen[p] = true
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{
					Kind:   ArtifactNativeMessaging,
					Path:   p,
					Reason: "not_recorded_by_clawdline",
				})
			}
		}
	}

	sort.Slice(plan.AutoRemove, func(i, j int) bool { return plan.AutoRemove[i].Path < plan.AutoRemove[j].Path })
	sort.Slice(plan.ManualReview, func(i, j int) bool { return plan.ManualReview[i].Path < plan.ManualReview[j].Path })
	return plan
}

// RemoveOwnedArtifact deletes a single verified Clawdline-exclusive regular
// file outside stateDir via its pinned parent os.Root, enforcing kind/location
// policy and re-checking Lstat, SameFile, and SHA-256 right before root.Remove.
// Never calls RemoveAll and never auto-removes shared Whisper models.
func RemoveOwnedArtifact(stateDir string, item PurgeArtifact) (bool, error) {
	if item.Kind != ArtifactNativeMessaging {
		return false, nil
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return false, err
	}
	cleanState := filepath.Clean(absState)
	cleanTarget := filepath.Clean(item.Path)
	if !filepath.IsAbs(cleanTarget) || isUnderDir(cleanTarget, cleanState) {
		return false, nil
	}
	if !artifactPathAllowedByKind(item.Kind, cleanTarget, "") {
		return false, nil
	}

	manifest, err := ReadOwnershipManifest(cleanState)
	if err != nil {
		return false, err
	}
	var expected string
	for _, rec := range manifest.Records {
		if rec.Kind == item.Kind && filepath.Clean(rec.Path) == cleanTarget {
			expected = rec.SHA256
			break
		}
	}
	if expected == "" {
		return false, nil
	}

	parent := filepath.Dir(cleanTarget)
	base := filepath.Base(cleanTarget)
	root, err := os.OpenRoot(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer root.Close()

	lstatBefore, err := root.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !lstatBefore.Mode().IsRegular() {
		return false, nil
	}
	matched, nonReg, exists, err := verifyInRootSHA256(root, base, expected)
	if err != nil || !exists || nonReg || !matched {
		return false, err
	}
	lstatFinal, err := root.Lstat(base)
	if err != nil || !lstatFinal.Mode().IsRegular() || !os.SameFile(lstatBefore, lstatFinal) {
		return false, err
	}
	if err := root.Remove(base); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func artifactPathAllowedByKind(kind ExternalArtifactKind, cleanAbsPath, homeDir string) bool {
	if !filepath.IsAbs(cleanAbsPath) {
		return false
	}
	base := filepath.Base(cleanAbsPath)
	parent := filepath.Dir(cleanAbsPath)
	switch kind {
	case ArtifactNativeMessaging:
		return base == "com.clawdline.browser.json" && filepath.Base(parent) == "NativeMessagingHosts"
	case ArtifactWhisperModel:
		if !strings.HasSuffix(strings.ToLower(base), ".bin") || base == ".bin" {
			return false
		}
		if homeDir != "" {
			expectedDir := filepath.Clean(filepath.Join(homeDir, ".cache", "whisper"))
			return filepath.Clean(parent) == expectedDir
		}
		return filepath.Base(parent) == "whisper" && filepath.Base(filepath.Dir(parent)) == ".cache"
	default:
		return false
	}
}

func externalChromeHostManifestPath(goos, homeDir string, getenv func(string) string) string {
	var chromeDir string
	switch goos {
	case "darwin":
		if homeDir != "" {
			chromeDir = filepath.Join(homeDir, "Library", "Application Support", "Google", "Chrome")
		}
	case "windows":
		if local := getenv("LOCALAPPDATA"); local != "" {
			chromeDir = filepath.Join(local, "Google", "Chrome", "User Data")
		}
	case "linux":
		if cfg := getenv("XDG_CONFIG_HOME"); cfg != "" {
			chromeDir = filepath.Join(cfg, "google-chrome")
		} else if homeDir != "" {
			chromeDir = filepath.Join(homeDir, ".config", "google-chrome")
		}
	}
	if chromeDir == "" {
		return ""
	}
	return filepath.Join(chromeDir, "NativeMessagingHosts", "com.clawdline.browser.json")
}

func isUnderDir(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
