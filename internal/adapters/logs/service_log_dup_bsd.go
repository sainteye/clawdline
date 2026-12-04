//go:build unix && !linux

package logs

import sysunix "golang.org/x/sys/unix"

func dupServiceLogFD(oldfd, newfd int) error {
	return sysunix.Dup2(oldfd, newfd)
}
