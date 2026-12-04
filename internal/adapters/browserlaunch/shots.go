package browserlaunch

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BrowserShotRetentionSecondsLimit is how long default browser screenshots
// saved under <state>/browser-shots/ are kept before browser upkeep removes them.
const BrowserShotRetentionSecondsLimit = 24 * 60 * 60

// ShotsDir returns the managed directory for default browser screenshots.
func ShotsDir(stateDir string) string {
	return filepath.Join(stateDir, "browser-shots")
}

// WriteDefaultShot atomically writes a default browser screenshot into
// <stateDir>/browser-shots/ so both CLI and daemon share the same retention root.
func WriteDefaultShot(stateDir string, data []byte) (string, error) {
	dir := ShotsDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("shot-%d-%s.jpg", time.Now().Unix(), hex.EncodeToString(rnd[:]))
	tmp, err := os.CreateTemp(dir, ".shot-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	finalPath := filepath.Join(dir, name)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return finalPath, nil
}

// PruneOldShots removes managed default screenshots older than
// BrowserShotRetentionSecondsLimit from <stateDir>/browser-shots/.
func PruneOldShots(stateDir string, now time.Time) int {
	if stateDir == "" {
		return 0
	}
	dirPath := ShotsDir(stateDir)
	info, err := os.Lstat(dirPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0
	}
	rootDir, err := os.OpenRoot(dirPath)
	if err != nil {
		return 0
	}
	defer rootDir.Close()
	dirFile, err := rootDir.Open(".")
	if err != nil {
		return 0
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return 0
	}
	cutoff := now.Add(-time.Duration(BrowserShotRetentionSecondsLimit) * time.Second)
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "shot-") || !strings.HasSuffix(name, ".jpg") {
			continue
		}
		st, err := rootDir.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			continue
		}
		if !st.Mode().IsRegular() || !st.ModTime().Before(cutoff) {
			continue
		}
		if err := rootDir.Remove(name); err == nil {
			removed++
		}
	}
	return removed
}
