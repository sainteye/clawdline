//go:build unix

package taskdir

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openProtectedTaskFile(dir, name string, create bool) (*os.File, error) {
	dirFD, err := unix.Open(filepath.Clean(dir), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirFD)
	var info unix.Stat_t
	if err := unix.Fstat(dirFD, &info); err != nil {
		return nil, err
	}
	if info.Uid != uint32(os.Geteuid()) || info.Mode&0o022 != 0 {
		return nil, ErrCredentialUnavailable
	}
	sealed := info.Mode&0o200 == 0
	// Opening a substituted FIFO must return without waiting for a writer.
	flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if create {
		flags |= unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL
	} else {
		flags |= unix.O_RDONLY
	}
	fd, err := unix.Openat(dirFD, name, flags, 0o600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	if create {
		if err := unix.Fchmod(fd, 0o600); err != nil {
			f.Close()
			return nil, err
		}
	}
	if err := unix.Fstat(fd, &info); err != nil {
		f.Close()
		return nil, err
	}
	mode := info.Mode & 0o7777
	// Verification gates seal their whole task directory after creation.
	private := mode == 0o600 || !create && sealed && mode == 0o400
	if info.Mode&unix.S_IFMT != unix.S_IFREG || !private || info.Uid != uint32(os.Geteuid()) || info.Nlink != 1 {
		f.Close()
		return nil, ErrCredentialUnavailable
	}
	return f, nil
}

// substitutedCredential is O_NOFOLLOW refusing a symbolic link put in place
// of the credential or its directory, which no later read can undo.
func substitutedCredential(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) || errors.Is(err, unix.ENOTDIR)
}
