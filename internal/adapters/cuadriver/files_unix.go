//go:build darwin || linux

package cuadriver

import (
	"errors"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func ownedByCurrentUser(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func trustedUnixOwner(info os.FileInfo, fallback bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (int(st.Uid) == os.Geteuid() || fallback && st.Uid == 0)
}

func verifyDirectory(dir string, fallback bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !trustedUnixOwner(info, fallback) || info.Mode().Perm()&0o022 != 0 ||
		(!fallback && info.Mode().Perm() != 0o700) {
		return errors.New("unsafe directory mode or owner")
	}
	return nil
}

func verifyFileTrust(_ *os.File, info os.FileInfo, executable, fallback bool) error {
	if !trustedUnixOwner(info, fallback) || info.Mode().Perm()&0o022 != 0 ||
		info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || (executable && info.Mode().Perm()&0o100 == 0) {
		return errors.New("unsafe file mode or owner")
	}
	return nil
}

func lockFile(path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	switch {
	case err != nil:
	case !fi.Mode().IsRegular():
		err = errors.New("lock is not a regular file")
	default:
		err = verifyFileTrust(f, fi, false, false)
	}
	if err == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrDriverBusy
		}
		return nil, err
	}
	return f, nil
}

func replaceFile(from, to string) error {
	return os.Rename(from, to)
}

func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
