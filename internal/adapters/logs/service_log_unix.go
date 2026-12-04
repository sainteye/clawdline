//go:build unix

package logs

import (
	"errors"
	"os"
)

func rotateServiceLogPlatform(stateDir string, limitBytes int64) (bool, error) {
	return rotateServiceLogUnix(stateDir, limitBytes, true)
}

func rotateServiceLogUnix(stateDir string, limitBytes int64, requireAttached bool) (bool, error) {
	dirInfo, err := os.Lstat(stateDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	rootDir, err := os.OpenRoot(stateDir)
	if err != nil {
		return false, err
	}
	defer rootDir.Close()

	info, err := rootDir.Lstat("service.log")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() < limitBytes {
		return false, nil
	}

	var matchedFDs []int
	for _, pair := range []struct {
		file *os.File
		fd   int
	}{
		{os.Stdout, 1},
		{os.Stderr, 2},
	} {
		if st, err := pair.file.Stat(); err == nil && os.SameFile(info, st) {
			matchedFDs = append(matchedFDs, pair.fd)
		}
	}
	// Never rename a live service's log when this process's stdout/stderr are
	// not attached to that exact inode (e.g. interactive terminal or secondary
	// invocation before port bind).
	if requireAttached && len(matchedFDs) == 0 {
		return false, nil
	}

	if prevInfo, err := rootDir.Lstat("service.previous.log"); err == nil && !prevInfo.Mode().IsRegular() {
		return false, errors.New("service.previous.log is not a regular file")
	}
	if err := rootDir.Rename("service.log", "service.previous.log"); err != nil {
		return false, err
	}
	fresh, err := rootDir.OpenFile("service.log", os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return true, err
	}
	defer fresh.Close()
	for _, targetFD := range matchedFDs {
		if err := dupServiceLogFD(int(fresh.Fd()), targetFD); err != nil {
			return true, err
		}
	}
	return true, nil
}
