//go:build linux

package logs

import sysunix "golang.org/x/sys/unix"

func dupServiceLogFD(oldfd, newfd int) error {
	return sysunix.Dup3(oldfd, newfd, 0)
}
