package projectassistantstore

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func ScratchIdentity(key pa.BotKey) string {
	return (Attachments{}).botDir(key)
}

// Scratch uses the attachment store's Bot identities in a separate namespace.
func (s Outputs) Scratch(key pa.BotKey) (string, error) {
	if s.ScratchDir == "" {
		return "", nil
	}
	parent, parentPath, err := s.openScratchParent(true)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	name := ScratchIdentity(key)
	if err = mkdirPrivate(parent, name); err != nil {
		return "", err
	}
	root, err := openPrivate(parent, name)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return filepath.Join(parentPath, name), nil
}

func (s Outputs) openScratchParent(create bool) (*os.Root, string, error) {
	path, err := filepath.Abs(s.ScratchDir)
	if err != nil {
		return nil, "", err
	}
	base := filepath.Dir(path)
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return nil, "", err
		}
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return nil, "", err
	}
	parent, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	defer parent.Close()
	name := filepath.Base(path)
	if create {
		if err = mkdirPrivate(parent, name); err != nil {
			return nil, "", err
		}
	}
	root, err := openPrivate(parent, name)
	return root, filepath.Join(base, name), err
}

func mkdirPrivate(root *os.Root, name string) error {
	err := root.Mkdir(name, 0700)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func openPrivate(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || (runtime.GOOS != "windows" && before.Mode().Perm()&0077 != 0) {
		return nil, os.ErrPermission
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, os.ErrPermission
	}
	return root, nil
}
