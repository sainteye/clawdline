package browserbridge

import (
	"os"
	"path/filepath"
	"strings"
)

// Walk pinned directory handles from the volume root. Matching the identity
// before and after opening each component prevents a renamed directory or
// symlink from redirecting the check to a different file.
func openUploadPath(path string) (*os.File, os.FileInfo, error) {
	volume := filepath.VolumeName(path) + string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(path, volume), string(filepath.Separator))
	root, err := os.OpenRoot(volume)
	if err != nil {
		return nil, nil, err
	}
	defer func() { root.Close() }()
	for _, part := range parts[:len(parts)-1] {
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() {
			return nil, nil, os.ErrInvalid
		}
		child, err := root.OpenRoot(part)
		if err != nil {
			return nil, nil, err
		}
		root.Close()
		root = child
		opened, err := root.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			return nil, nil, os.ErrInvalid
		}
	}
	name := parts[len(parts)-1]
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, nil, os.ErrInvalid
	}
	file, err := openUploadRegular(root, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		file.Close()
		return nil, nil, os.ErrInvalid
	}
	return file, info, nil
}
