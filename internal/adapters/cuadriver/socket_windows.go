package cuadriver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func prepareEndpoint(context.Context, string) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return `\\.\pipe\clawdline-cua-` + hex.EncodeToString(nonce[:]), nil
}

func cleanupEndpoint(string) error { return nil }

func dialEndpoint(ctx context.Context, endpoint string, pid int) (deadlineStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
		return nil, errEndpointNotReady
	}
	if err != nil {
		return nil, err
	}
	var peer uint32
	err = windows.GetNamedPipeServerProcessId(h, &peer)
	if err != nil || peer != uint32(pid) {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: named pipe peer is not the launched process", ErrDriverIntegrityFailed)
	}
	return os.NewFile(uintptr(h), endpoint), nil
}

func setProcessAttributes(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
