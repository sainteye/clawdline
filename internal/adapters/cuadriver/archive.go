package cuadriver

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const licenseName = "cua-driver.LICENSE"

type extraction struct {
	ctx    context.Context
	stage  string
	target releaseTarget
	seen   map[string]bool
	bytes  int64
}

func extractArchive(ctx context.Context, archive io.ReaderAt, size int64, stage string, target releaseTarget) ([]string, error) {
	extract := extraction{ctx: ctx, stage: stage, target: target, seen: make(map[string]bool)}
	var err error
	switch {
	case strings.HasSuffix(target.Asset, ".tar.gz"):
		err = extract.tarGzip(io.NewSectionReader(archive, 0, size))
	case strings.HasSuffix(target.Asset, ".zip"):
		err = extract.zip(archive, size)
	default:
		err = errors.New("unsupported driver archive format")
	}
	if errors.Is(err, tar.ErrInsecurePath) || errors.Is(err, zip.ErrInsecurePath) {
		return nil, fmt.Errorf("%w: unsafe archive entry path", ErrDriverIntegrityFailed)
	}
	if err != nil {
		return nil, err
	}
	names := slices.Clone(target.Files)
	for _, name := range names {
		if !extract.seen[name] {
			return nil, fmt.Errorf("%w: %s is missing from archive", ErrDriverIntegrityFailed, name)
		}
	}
	if extract.seen[licenseName] {
		names = append(names, licenseName)
	}
	return names, nil
}

func (e *extraction) tarGzip(source io.Reader) error {
	gz, err := gzip.NewReader(source)
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(contextReader{ctx: e.ctx, Reader: gz})
	for {
		header, err := reader.Next()
		if err == io.EOF {
			// Read the gzip trailer to check framing and checksum.
			_, err := io.Copy(io.Discard, contextReader{ctx: e.ctx, Reader: gz})
			return err
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%w: unsupported tar entry type", ErrDriverIntegrityFailed)
		}
		name, err := e.destination(header.Name, header.Typeflag == tar.TypeDir)
		if err != nil {
			return err
		}
		if name != "" {
			if err := e.write(name, header.Size, reader); err != nil {
				return err
			}
		}
	}
}

func (e *extraction) zip(source io.ReaderAt, size int64) error {
	folder, err := zip.NewReader(source, size)
	if err != nil {
		return err
	}
	for _, member := range folder.File {
		mode := member.Mode()
		if !mode.IsDir() && !mode.IsRegular() {
			return fmt.Errorf("%w: unsupported zip entry type", ErrDriverIntegrityFailed)
		}
		name, err := e.destination(member.Name, mode.IsDir())
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if member.UncompressedSize64 > MaxExtractBytes {
			return ErrExtractTooLarge
		}
		reader, err := member.Open()
		if err != nil {
			return err
		}
		err = e.write(name, int64(member.UncompressedSize64), reader)
		reader.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *extraction) destination(name string, isDir bool) (string, error) {
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\:\x00") ||
		slices.Contains(strings.Split(name, "/"), "..") {
		return "", fmt.Errorf("%w: unsafe archive entry path", ErrDriverIntegrityFailed)
	}
	if isDir {
		return "", nil
	}
	base := path.Base(name)
	if slices.Contains(e.target.Files, base) {
		return base, nil
	}
	switch strings.ToUpper(base) {
	case "LICENSE", "LICENSE.TXT", "LICENSE.MD", licenseNameUpper:
		return licenseName, nil
	default:
		return "", nil
	}
}

const licenseNameUpper = "CUA-DRIVER.LICENSE"

func (e *extraction) write(name string, size int64, r io.Reader) error {
	if e.seen[name] {
		return fmt.Errorf("%w: duplicate driver archive entry", ErrDriverIntegrityFailed)
	}
	remaining := int64(MaxExtractBytes) - e.bytes
	if size < 0 || size > remaining {
		return ErrExtractTooLarge
	}
	h := sha256.New()
	src := contextReader{ctx: e.ctx, Reader: r}
	bounded := &io.LimitedReader{R: src, N: size + 1}
	mode := os.FileMode(0o700)
	if name == licenseName {
		mode = 0o600
	}
	err := writeStaged(filepath.Join(e.stage, name), mode, io.TeeReader(bounded, h))
	if err != nil {
		return err
	}
	n := size + 1 - bounded.N
	if n > remaining {
		return ErrExtractTooLarge
	}
	if n != size {
		return fmt.Errorf("%w: archive entry size mismatch", ErrDriverIntegrityFailed)
	}
	if name != licenseName && hex.EncodeToString(h.Sum(nil)) != e.target.BinarySHA256[name] {
		return fmt.Errorf("%w: extracted executable digest mismatch", ErrDriverIntegrityFailed)
	}
	e.seen[name] = true
	e.bytes += n
	return nil
}
