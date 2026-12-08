package projectassistantstore

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

const scratchClaimPrefix = ".clawdline-scratch-reclaim-"

type scratchAction int

const (
	scratchKept scratchAction = iota
	scratchRemoved
	scratchGone
)

// Rename claims exactly one current directory entry before its identity is
// checked. A writer can now install a replacement at the original path
// without it being affected by the deletion decision about this claim.
func claimScratchFile(dir *os.Root, file scratchFile) (scratchAction, error) {
	claim := scratchClaimPrefix + rand.Text()
	if err := dir.Mkdir(claim, 0700); err != nil {
		return scratchKept, err
	}
	if err := dir.WriteFile(filepath.Join(claim, "source"), []byte(file.path), 0600); err != nil {
		return scratchKept, errors.Join(err, clearScratchClaim(dir, claim))
	}
	staged := filepath.Join(claim, "file")
	if err := dir.Rename(file.path, staged); err != nil {
		cleanupErr := clearScratchClaim(dir, claim)
		if errors.Is(err, os.ErrNotExist) {
			return scratchGone, cleanupErr
		}
		return scratchKept, errors.Join(err, cleanupErr)
	}
	got, err := dir.Lstat(staged)
	if err != nil || !sameScratchFile(file.info, got) {
		return scratchKept, errors.Join(err, restoreScratchClaim(dir, claim, file.path))
	}
	if err = dir.Remove(staged); err != nil {
		return scratchKept, errors.Join(err, restoreScratchClaim(dir, claim, file.path))
	}
	return scratchRemoved, clearScratchClaim(dir, claim)
}

func sameScratchFile(before, after fs.FileInfo) bool {
	return after != nil && after.Mode().IsRegular() && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func restoreScratchClaim(dir *os.Root, claim, original string) error {
	staged := filepath.Join(claim, "file")
	// Link is atomic and fails if a writer has already filled the old path.
	// Any unrestored bytes remain in the claim with their original path.
	if err := dir.Link(staged, original); err != nil {
		return err
	}
	if err := dir.Remove(staged); err != nil {
		return err
	}
	return clearScratchClaim(dir, claim)
}

func clearScratchClaim(dir *os.Root, claim string) error {
	err := dir.Remove(filepath.Join(claim, "source"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return dir.Remove(claim)
}

func recoverScratchClaims(dir *os.Root) error {
	rows, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var recoveryErr error
	for _, row := range rows {
		if row.IsDir() && strings.HasPrefix(row.Name(), scratchClaimPrefix) {
			recoveryErr = errors.Join(recoveryErr, recoverScratchClaim(dir, row.Name()))
		}
	}
	return recoveryErr
}

func recoverScratchClaim(dir *os.Root, claim string) error {
	staged := filepath.Join(claim, "file")
	existing, err := dir.Lstat(staged)
	if errors.Is(err, os.ErrNotExist) {
		return clearScratchClaim(dir, claim)
	}
	if err != nil {
		return err
	}
	source, err := readScratchClaimSource(dir, filepath.Join(claim, "source"))
	original := string(source)
	if err != nil || !filepath.IsLocal(original) || original == "." || strings.HasPrefix(original, scratchClaimPrefix) {
		return errors.Join(err, os.ErrInvalid)
	}
	if info, err := dir.Lstat(original); err == nil && os.SameFile(existing, info) {
		// Interrupted after restoration linked the original pathname.
		if err := dir.Remove(staged); err != nil {
			return err
		}
		return clearScratchClaim(dir, claim)
	}
	return restoreScratchClaim(dir, claim, original)
}

func readScratchClaimSource(dir *os.Root, path string) ([]byte, error) {
	info, err := dir.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > capacity.MaximumBotFrameBytes {
		return nil, errors.Join(err, os.ErrInvalid)
	}
	f, err := openOutput(dir, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, capacity.MaximumBotFrameBytes+1))
	if len(data) > capacity.MaximumBotFrameBytes {
		return nil, os.ErrInvalid
	}
	return data, err
}
