package cuadriver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

const installedRecordName = "cua-driver.installed.json"

type installedRecord struct {
	Version       string            `json:"version"`
	Tag           string            `json:"tag"`
	Target        string            `json:"target"`
	Asset         string            `json:"asset"`
	ArchiveSHA256 string            `json:"archive_sha256"`
	BinarySHA256  map[string]string `json:"binary_sha256"`
}

func recordFor(manifest releaseManifest, key string, target releaseTarget) installedRecord {
	return installedRecord{
		Version: manifest.Version, Tag: manifest.Tag, Target: key,
		Asset: target.Asset, ArchiveSHA256: target.SHA256, BinarySHA256: target.BinarySHA256,
	}
}

func verifyInstallation(ctx context.Context, bin string, expected installedRecord, names []string, fallback bool) (string, error) {
	primary := filepath.Join(bin, names[0])
	if _, err := os.Lstat(primary); errors.Is(err, os.ErrNotExist) {
		if !fallback {
			if _, receiptErr := os.Lstat(filepath.Join(bin, installedRecordName)); !errors.Is(receiptErr, os.ErrNotExist) {
				return "", fmt.Errorf("%w: installed executable is missing", ErrDriverIntegrityFailed)
			}
		}
		return "", ErrDriverMissing
	} else if err != nil {
		return "", fmt.Errorf("%w: inspect executable: %v", ErrDriverIntegrityFailed, err)
	}

	root, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return "", fmt.Errorf("%w: resolve binary directory: %v", ErrDriverIntegrityFailed, err)
	}
	if err := verifyDirectory(bin, fallback); err != nil {
		return "", fmt.Errorf("%w: binary directory: %v", ErrDriverIntegrityFailed, err)
	}
	if !fallback {
		if err := verifyRecord(root, expected); err != nil {
			return "", err
		}
	}

	var executable string
	for _, name := range names {
		p, f, err := openTrustedFile(root, name, true, fallback)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %v", ErrDriverIntegrityFailed, name, err)
		}
		digest, err := hashExecutable(ctx, f)
		f.Close()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil || digest != expected.BinarySHA256[name] || digest == "" {
			return "", fmt.Errorf("%w: %s digest verification failed", ErrDriverIntegrityFailed, name)
		}
		if executable == "" {
			executable = p
		}
	}
	return executable, nil
}

// primaryPresent reports whether the first pinned file exists in dir,
// without opening or hashing it.
func primaryPresent(dir string, names []string) bool {
	_, err := os.Lstat(filepath.Join(dir, names[0]))
	return err == nil
}

func verifyRecord(root string, expected installedRecord) error {
	_, f, err := openTrustedFile(root, installedRecordName, false, false)
	if err != nil {
		return fmt.Errorf("%w: installation receipt: %v", ErrDriverIntegrityFailed, err)
	}
	defer f.Close()
	// The pinned receipt contains at most two fixed-size digests.
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var actual installedRecord
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &actual) != nil ||
		actual.Version != expected.Version || actual.Tag != expected.Tag ||
		actual.Target != expected.Target || actual.Asset != expected.Asset ||
		actual.ArchiveSHA256 != expected.ArchiveSHA256 || !maps.Equal(actual.BinarySHA256, expected.BinarySHA256) {
		return fmt.Errorf("%w: installation receipt does not match the pinned release", ErrDriverIntegrityFailed)
	}
	return nil
}

func openTrustedFile(root, name string, executable, fallback bool) (string, *os.File, error) {
	dest, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(root, dest)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, errors.New("symlink escapes the binary directory")
	}

	// The driver finds its Windows UIA companion beside the resolved executable.
	// Do not let an in-directory link redirect either file to a different basename.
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
		err = verifyFileTrust(f, actual, executable, fallback)
	}
	if err != nil {
		f.Close()
		return "", nil, err
	}
	return dest, f, nil
}

func hashExecutable(ctx context.Context, r io.Reader) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(contextReader{ctx: ctx, Reader: r}, MaxExtractBytes+1))
	if err != nil {
		return "", err
	}
	if n > MaxExtractBytes {
		return "", ErrExtractTooLarge
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
