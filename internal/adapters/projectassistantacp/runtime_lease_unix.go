//go:build unix

package projectassistantacp

import (
	"errors"
	"os"
	"syscall"
)

func acquireRuntimeLeaseLock(f *os.File) (locked bool, supported bool, err error) {
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, true, nil
	}
	return false, true, err
}

func releaseRuntimeLeaseLock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
