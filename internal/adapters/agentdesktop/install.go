package agentdesktop

import (
	"archive/tar"
	"compress/gzip"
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

	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
)

const (
	officialDownloadBase = "https://github.com/vercel-labs/agent-desktop/releases/download"
	installTimeout       = 2 * time.Minute
	driverBinDirName     = "computer-driver-agent-desktop"
	installedRecordName  = "installed.json"
)

type InstallOptions struct {
	StateDir string
	// BaseURL overrides the release download base for mirrors and tests.
	// Archive and extracted binary SHA-256 digests are still enforced.
	BaseURL string
}

// Install downloads and verifies the pinned agent-desktop release for this
// platform into a private directory under StateDir.
func Install(ctx context.Context, opts InstallOptions) error {
	return installRelease(ctx, opts, pinnedRelease(), currentTarget())
}

func installRelease(ctx context.Context, opts InstallOptions, manifest releaseManifest, key string) error {
	target, ok := manifest.Targets[key]
	if !ok {
		return ErrPlatformUnsupported
	}
	if opts.StateDir == "" {
		return fmt.Errorf("%w: state directory is empty", ErrDriverUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()

	bin := filepath.Join(opts.StateDir, driverBinDirName)
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(bin, 0o700)

	stage, err := os.MkdirTemp(bin, ".agent-desktop-install-")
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
	if err := downloadArchive(ctx, strings.TrimRight(base, "/")+"/"+manifest.Tag+"/"+target.Asset, target.SHA256, archive); err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	names, err := extractTarGz(archive, stage, target)
	if err != nil {
		return err
	}
	recordBytes, err := json.Marshal(recordFor(manifest, key, target))
	if err != nil {
		return err
	}
	recordStage := filepath.Join(stage, installedRecordName)
	if err := os.WriteFile(recordStage, recordBytes, 0o600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(bin, name)); err != nil {
			return err
		}
	}
	return os.Rename(recordStage, filepath.Join(bin, installedRecordName))
}

func downloadArchive(ctx context.Context, url, expectedSHA256 string, dst io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent-desktop download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > cuadriver.MaxDownloadBytes {
		return fmt.Errorf("%w: archive exceeds limit", ErrDriverIntegrityFailed)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, cuadriver.MaxDownloadBytes+1))
	if err != nil {
		return err
	}
	if n > cuadriver.MaxDownloadBytes {
		return fmt.Errorf("%w: archive exceeds limit", ErrDriverIntegrityFailed)
	}
	if hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return fmt.Errorf("%w: release archive digest mismatch", ErrDriverIntegrityFailed)
	}
	return nil
}

func extractTarGz(r io.Reader, stage string, target releaseTarget) ([]string, error) {
	want := make(map[string]string, len(target.Files))
	for _, f := range target.Files {
		want[f] = target.BinarySHA256[f]
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gzip archive", ErrDriverIntegrityFailed)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var extracted []string
	seen := map[string]bool{}
	var total int64

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid tar archive", ErrDriverIntegrityFailed)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: unexpected archive entry type %d", ErrDriverIntegrityFailed, hdr.Typeflag)
		}
		base := filepath.Base(hdr.Name)
		if base == "." || base == ".." || strings.Contains(hdr.Name, "..") {
			return nil, fmt.Errorf("%w: unsafe archive entry %q", ErrDriverIntegrityFailed, hdr.Name)
		}
		expectedDigest, ok := want[base]
		if !ok || expectedDigest == "" {
			continue
		}
		if seen[base] {
			return nil, fmt.Errorf("%w: duplicate entry %q", ErrDriverIntegrityFailed, base)
		}
		seen[base] = true

		dstPath := filepath.Join(stage, base)
		f, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		remaining := cuadriver.MaxExtractBytes - total
		n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(tr, remaining+1))
		closeErr := f.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		total += n
		if total > cuadriver.MaxExtractBytes {
			return nil, fmt.Errorf("%w: extracted size exceeds limit", ErrDriverIntegrityFailed)
		}
		if hex.EncodeToString(h.Sum(nil)) != expectedDigest {
			return nil, fmt.Errorf("%w: binary digest mismatch for %s", ErrDriverIntegrityFailed, base)
		}
		extracted = append(extracted, base)
	}

	if len(extracted) != len(target.Files) {
		return nil, fmt.Errorf("%w: archive missing expected binaries", ErrDriverIntegrityFailed)
	}
	return extracted, nil
}
