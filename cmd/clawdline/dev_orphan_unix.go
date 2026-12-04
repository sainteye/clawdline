//go:build unix

package main

import (
	"errors"
	"syscall"
)

func devProcessGone(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return errors.Is(err, syscall.ESRCH)
}
