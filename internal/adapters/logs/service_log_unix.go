//go:build unix

package logs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func rotateServiceLogPlatform(stateDir string, limitBytes int64) (bool, error) {
	logPath := ServiceLogPath(stateDir)
	info, err := os.Lstat(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() < limitBytes {
		return false, nil
	}
	prevPath := filepath.Join(stateDir, "service.previous.log")
	if prevInfo, err := os.Lstat(prevPath); err == nil && !prevInfo.Mode().IsRegular() {
		return false, errors.New("service.previous.log is not a regular file")
	}
	if err := os.Rename(logPath, prevPath); err != nil {
		return false, err
	}
	fresh, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return true, err
	}
	defer fresh.Close()
	for _, pair := range []struct {
		file *os.File
		fd   int
	}{
		{os.Stdout, 1},
		{os.Stderr, 2},
	} {
		if st, err := pair.file.Stat(); err == nil && os.SameFile(info, st) {
			_ = syscall.Dup2(int(fresh.Fd()), pair.fd)
		}
	}
	return true, nil
}
