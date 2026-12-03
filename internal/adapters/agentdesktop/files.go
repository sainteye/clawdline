package agentdesktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func privateDirectory(root, name string) (string, error) {
	if root == "" {
		return "", errors.New("driver state directory is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err := verifyDirectory(root, true); err != nil {
		return "", fmt.Errorf("%w: state or runtime directory: %v", ErrDriverIntegrityFailed, err)
	}
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if err := verifyDirectory(dir, false); err != nil {
		return "", fmt.Errorf("%w: private directory: %v", ErrDriverIntegrityFailed, err)
	}
	return dir, nil
}
