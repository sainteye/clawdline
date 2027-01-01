package resourcefs

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

const legacyRemovalClaimPrefix = ".clawdline-removal-"

// RemoveReviewedLegacyScratch removes only the entries in a matching snapshot
// of the opened task directory. Each name is claimed before it is unlinked,
// so an entry substituted between verification and rename is retained.
func RemoveReviewedLegacyScratch(ctx context.Context, parentDir, name, expectedDigest string) error {
	if parentDir == "" || (name != "work" && name != "artifacts") || expectedDigest == "" {
		return ErrUnsafe
	}
	parentInfo, err := os.Lstat(parentDir)
	if err != nil || !parentInfo.IsDir() {
		return ErrUnsafe
	}
	parent, err := os.OpenRoot(parentDir)
	if err != nil {
		return err
	}
	defer parent.Close()
	opened, err := parent.Stat(".")
	if err != nil || !os.SameFile(parentInfo, opened) {
		return ErrChanged
	}
	expected, err := parent.Lstat(name)
	if err != nil || !expected.IsDir() || !sameFilesystem(parentInfo, expected) {
		return ErrUnsafe
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	opened, err = dir.Stat(".")
	if err != nil || !os.SameFile(expected, opened) {
		return ErrChanged
	}
	inventory := make(map[string][]legacyEntry)
	scratch := name == "work"
	current, err := snapshotWithOptions(ctx, dir, false, true, scratch, !scratch, func(relative string, info os.FileInfo) {
		if relative == "." {
			expected = info
			return
		}
		parent := path.Dir(relative)
		inventory[parent] = append(inventory[parent], legacyEntry{name: info.Name(), info: info})
	})
	if err != nil {
		return err
	}
	if current.Digest != expectedDigest {
		return taskresource.ErrScratchChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := emptyReviewedDirectory(dir, ".", expected, parentInfo, inventory); err != nil {
		return err
	}
	if err := dir.Close(); err != nil {
		return err
	}
	// Only claim the top-level name when it is empty. An interrupted
	// recursive removal leaves its remaining entries under the task's path.
	named, err := parent.Lstat(name)
	if err != nil || !os.SameFile(expected, named) {
		return taskresource.ErrScratchChanged
	}
	claimed, err := claimLegacyEntry(parent, name, named)
	if err != nil {
		return err
	}
	return parent.Remove(claimed)
}

type legacyEntry struct {
	name string
	info os.FileInfo
}

func sameLegacyEntry(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func emptyReviewedDirectory(dir *os.Root, relative string, expected, filesystem os.FileInfo, inventory map[string][]legacyEntry) error {
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !sameLegacyEntry(expected, actual) || !sameFilesystem(filesystem, actual) {
		return taskresource.ErrScratchChanged
	}
	if actual.Mode().Perm()&0o700 != 0o700 {
		if err := file.Chmod(actual.Mode().Perm() | 0o700); err != nil {
			return err
		}
	}
	for _, entry := range inventory[relative] {
		expected := entry.info
		if expected.IsDir() {
			before, err := dir.Lstat(entry.name)
			if err != nil || !sameLegacyEntry(expected, before) {
				return taskresource.ErrScratchChanged
			}
			child, err := dir.OpenRoot(entry.name)
			if err != nil {
				return err
			}
			err = emptyReviewedDirectory(child, path.Join(relative, entry.name), expected, filesystem, inventory)
			closeErr := child.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			// A read-only module directory may not be renameable until it
			// has been chmodded through its verified descriptor and emptied.
			expected, err = dir.Lstat(entry.name)
			if err != nil || !os.SameFile(entry.info, expected) {
				return taskresource.ErrScratchChanged
			}
		}
		claimed, err := claimLegacyEntry(dir, entry.name, expected)
		if err != nil {
			return err
		}
		if err := dir.Remove(claimed); err != nil {
			return fmt.Errorf("retained at %s/%s: %w", dir.Name(), claimed, err)
		}
	}
	entries, err := file.ReadDir(1)
	if len(entries) != 0 {
		return taskresource.ErrScratchChanged
	}
	if err != io.EOF {
		return err
	}
	return nil
}

func claimLegacyEntry(parent *os.Root, name string, expected os.FileInfo) (string, error) {
	info, err := parent.Lstat(name)
	if err != nil || !sameLegacyEntry(expected, info) {
		return "", taskresource.ErrScratchChanged
	}
	claimed := legacyRemovalClaimPrefix + uuid.NewString()
	if err := parent.Rename(name, claimed); err != nil {
		return "", err
	}
	info, err = parent.Lstat(claimed)
	if err != nil || !sameLegacyEntry(expected, info) {
		return "", fmt.Errorf("%w: retained %s at %s/%s", taskresource.ErrScratchChanged, name, parent.Name(), claimed)
	}
	return claimed, nil
}
