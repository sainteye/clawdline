package cuadriver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const officialDownloadBase = "https://github.com/trycua/cua/releases/download"
const installTimeout = 2 * time.Minute

type InstallOptions struct {
	StateDir string
	// BaseURL overrides the release download base for mirrors and tests.
	// The adapter still requires the embedded archive and executable hashes.
	BaseURL string
}

// driverBinDirName is the private 0700 subdirectory under StateDir that holds
// the pinned driver binaries and receipt. It is kept separate from Clawdline's
// 0755 <state>/bin PATH directory so existing daemon state never breaks launch
// or install verification.
const driverBinDirName = "computer-driver"

// Install downloads the platform's pinned release. The installed receipt is
// published after the binaries, and a partial installation can be retried.
func Install(ctx context.Context, opts InstallOptions) error {
	return installRelease(ctx, opts, pinnedRelease(), currentTarget())
}

func installRelease(ctx context.Context, opts InstallOptions, manifest releaseManifest, key string) error {
	target, ok := manifest.Targets[key]
	if !ok {
		return ErrPlatformUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()

	bin, err := privateDirectory(opts.StateDir, driverBinDirName)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(bin, ".cua-driver-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive, err := os.CreateTemp(stage, "archive-")
	if err != nil {
		return err
	}
	defer archive.Close()
	base := opts.BaseURL
	if base == "" {
		base = officialDownloadBase
	}
	size, err := downloadArchive(ctx, strings.TrimRight(base, "/")+"/"+manifest.Tag+"/"+target.Asset, target.SHA256, archive)
	if err != nil {
		return err
	}
	names, err := extractArchive(ctx, archive, size, stage, target)
	if err != nil {
		return err
	}
	record, err := json.Marshal(recordFor(manifest, key, target))
	if err != nil {
		return err
	}
	if err := writeStaged(filepath.Join(stage, installedRecordName), 0o600, strings.NewReader(string(record))); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(bin, ".cua-driver-install.lock"))
	if err != nil {
		return err
	}
	defer unlock.Close()
	for _, name := range names {
		if err := replaceFile(filepath.Join(stage, name), filepath.Join(bin, name)); err != nil {
			return err
		}
	}
	if err := syncDirectory(bin); err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(stage, installedRecordName), filepath.Join(bin, installedRecordName)); err != nil {
		return err
	}
	return syncDirectory(bin)
}

func downloadArchive(ctx context.Context, url, expectedSHA256 string, archive io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("driver download returned HTTP %d", response.StatusCode)
	}
	if response.ContentLength > MaxDownloadBytes {
		return 0, ErrDownloadTooLarge
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(archive, h), io.LimitReader(response.Body, MaxDownloadBytes+1))
	if err != nil {
		return 0, err
	}
	if n > MaxDownloadBytes {
		return 0, ErrDownloadTooLarge
	}
	if hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return 0, fmt.Errorf("%w: release archive digest mismatch", ErrDriverIntegrityFailed)
	}
	return n, nil
}

func writeStaged(path string, mode os.FileMode, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, r)
	if copyErr != nil {
		f.Close()
		return copyErr
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
