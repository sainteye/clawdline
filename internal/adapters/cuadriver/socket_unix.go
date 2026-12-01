//go:build darwin || linux

package cuadriver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func prepareEndpoint(ctx context.Context, dir string) (string, error) {
	endpoint := filepath.Join(dir, "cua.sock")
	exists, err := inspectSocket(endpoint)
	if err != nil {
		return "", err
	}
	if exists {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", endpoint)
		if err == nil {
			conn.Close()
			return "", ErrDriverBusy
		}
		if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := cleanupEndpoint(endpoint); err != nil {
			return "", err
		}
	}
	return endpoint, nil
}

func inspectSocket(endpoint string) (bool, error) {
	info, err := os.Lstat(endpoint)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSocket == 0 || !ownedByCurrentUser(info) {
		return false, fmt.Errorf("%w: unsafe Unix socket", ErrDriverIntegrityFailed)
	}
	return true, nil
}

func cleanupEndpoint(endpoint string) error {
	if exists, err := inspectSocket(endpoint); err != nil || !exists {
		return err
	}
	err := os.Remove(endpoint)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func dialEndpoint(ctx context.Context, endpoint string, pid int) (deadlineStream, error) {
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", endpoint)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, errEndpointNotReady
	}
	if err != nil {
		return nil, err
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err == nil {
		var actual int
		var peerErr error
		err = raw.Control(func(fd uintptr) {
			actual, peerErr = socketPeerPID(int(fd))
		})
		if err == nil {
			err = peerErr
		}
		if err == nil && actual != pid {
			err = fmt.Errorf("%w: Unix socket peer is not the launched process", ErrDriverIntegrityFailed)
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func setProcessAttributes(*exec.Cmd) {}
