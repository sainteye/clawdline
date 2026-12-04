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
// digest at creation time. Uninstalling with --purge removes an external file
// automatically only when this manifest names it and its current on-disk SHA-256
// still matches.
const OwnershipFile = "install-ownership.json"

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

// PurgePlan separates external artifacts that have verified Clawdline ownership
// proof from shared, modified, or unrecorded artifacts that stay for manual review.
type PurgePlan struct {
	AutoRemove   []PurgeArtifact
	ManualReview []PurgeArtifact
}

var ownershipMu sync.Mutex

// RecordExternalArtifact atomically records or updates an external artifact in
// <stateDir>/install-ownership.json using os.OpenRoot so symlinks in stateDir
// cannot redirect manifest writes.
func RecordExternalArtifact(stateDir string, kind ExternalArtifactKind, artifactPath, sha256Hex string) error {
	if stateDir == "" || artifactPath == "" {
		return errors.New("state directory and artifact path are required")
	}
	cleanPath := filepath.Clean(artifactPath)
	if !filepath.IsAbs(cleanPath) {
		return errors.New("artifact path must be absolute")
	}
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !isHexSHA256(digest) {
		return errors.New("artifact sha256 must be 64 hex characters")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}

	ownershipMu.Lock()
	defer ownershipMu.Unlock()

	manifest, err := readOwnershipManifestLocked(stateDir)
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

	root, err := os.OpenRoot(stateDir)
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

// ReadOwnershipManifest reads <stateDir>/install-ownership.json via os.OpenRoot.
// A missing file returns an empty manifest and nil error.
func ReadOwnershipManifest(stateDir string) (OwnershipManifest, error) {
	ownershipMu.Lock()
	defer ownershipMu.Unlock()
	return readOwnershipManifestLocked(stateDir)
}

func readOwnershipManifestLocked(stateDir string) (OwnershipManifest, error) {
	if stateDir == "" {
		return OwnershipManifest{Version: 1}, nil
	}
	root, err := os.OpenRoot(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OwnershipManifest{Version: 1}, nil
		}
		return OwnershipManifest{}, err
	}
	defer root.Close()
	data, err := root.ReadFile(OwnershipFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OwnershipManifest{Version: 1}, nil
		}
		return OwnershipManifest{}, err
	}
	var m OwnershipManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return OwnershipManifest{}, err
	}
	if m.Version == 0 {
		m.Version = 1
	}
	return m, nil
}

// VerifyRegularFileSHA256 checks with Lstat that path is a regular non-symlink
// file whose SHA-256 digest equals expectedHex.
func VerifyRegularFileSHA256(path, expectedHex string) (matched bool, nonRegular bool, exists bool, err error) {
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, false, false, nil
		}
		return false, false, true, err
	}
	if !st.Mode().IsRegular() {
		return false, true, true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, false, true, err
	}
	defer f.Close()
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
// external artifact locations (Whisper models and Chrome NativeMessaging host
// manifests). It never touches user repository .codegraph directories and never
// marks unrecorded, modified, or symlinked files for automatic deletion.
func ClassifyPurgeArtifacts(stateDir, homeDir, goos string, getenv func(string) string) PurgePlan {
	if getenv == nil {
		getenv = os.Getenv
	}
	var plan PurgePlan
	seen := map[string]bool{}
	cleanState := ""
	if stateDir != "" {
		cleanState = filepath.Clean(stateDir)
	}

	manifest, err := ReadOwnershipManifest(stateDir)
	if err == nil {
		for _, rec := range manifest.Records {
			p := filepath.Clean(rec.Path)
			if !filepath.IsAbs(p) || isUnderDir(p, cleanState) || seen[p] {
				continue
			}
			seen[p] = true
			matched, nonReg, exists, verifyErr := VerifyRegularFileSHA256(p, rec.SHA256)
			if !exists {
				continue
			}
			switch {
			case verifyErr != nil:
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "unreadable"})
			case nonReg:
				plan.ManualReview = append(plan.ManualReview, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "symlink_or_non_regular"})
			case matched:
				plan.AutoRemove = append(plan.AutoRemove, PurgeArtifact{Kind: rec.Kind, Path: p, Reason: "ownership_verified"})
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

// RemoveOwnedArtifact deletes a single verified regular file outside stateDir,
// re-checking Lstat and SHA-256 right before unlink. Never calls RemoveAll.
func RemoveOwnedArtifact(stateDir string, item PurgeArtifact) (bool, error) {
	manifest, err := ReadOwnershipManifest(stateDir)
	if err != nil {
		return false, err
	}
	cleanTarget := filepath.Clean(item.Path)
	var expected string
	for _, rec := range manifest.Records {
		if filepath.Clean(rec.Path) == cleanTarget {
			expected = rec.SHA256
			break
		}
	}
	if expected == "" {
		return false, nil
	}
	matched, nonReg, exists, err := VerifyRegularFileSHA256(cleanTarget, expected)
	if err != nil || !exists || nonReg || !matched {
		return false, err
	}
	if err := os.Remove(cleanTarget); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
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
