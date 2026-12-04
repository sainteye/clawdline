package resourcefs

import (
	"errors"
	"os"
	pathpkg "path"
	"path/filepath"
)

// RemoveLegacyScratchRooted removes parentDir/name strictly inside os.Root
// bottom-up without ever following symlinks or chmodding symlink targets.
func RemoveLegacyScratchRooted(parentDir, name string) error {
	if parentDir == "" || name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return ErrUnsafe
	}
	parentInfo, err := os.Lstat(parentDir)
	if err != nil || !parentInfo.IsDir() || parentInfo.Mode()&os.ModeSymlink != 0 {
		return ErrUnsafe
	}
	parentRoot, err := os.OpenRoot(parentDir)
	if err != nil {
		return err
	}
	defer parentRoot.Close()
	st, err := parentRoot.Lstat(name)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return ErrUnsafe
	}
	scratchRoot, err := parentRoot.OpenRoot(name)
	if err != nil {
		return err
	}
	actual, err := scratchRoot.Stat(".")
	if err != nil || !os.SameFile(st, actual) {
		_ = scratchRoot.Close()
		return ErrChanged
	}
	if err := removeTreeInsideRoot(scratchRoot, "."); err != nil {
		_ = scratchRoot.Close()
		return err
	}
	if err := scratchRoot.Close(); err != nil {
		return err
	}
	return parentRoot.Remove(name)
}

func removeTreeInsideRoot(root *os.Root, rel string) error {
	st, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return root.Remove(rel)
	}
	if st.Mode().Perm()&0o700 != 0o700 {
		if err := root.Chmod(rel, st.Mode().Perm()|0o700); err != nil {
			return err
		}
	}
	dirFile, err := root.Open(rel)
	if err != nil {
		return err
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		child := entry.Name()
		if rel != "." {
			child = pathpkg.Join(rel, child)
		}
		childSt, err := root.Lstat(child)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if childSt.Mode()&os.ModeSymlink != 0 || !childSt.IsDir() {
			if err := root.Remove(child); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := removeTreeInsideRoot(root, child); err != nil {
			return err
		}
		if err := root.Remove(child); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
