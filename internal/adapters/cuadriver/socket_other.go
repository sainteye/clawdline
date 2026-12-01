//go:build !darwin && !linux && !windows

package cuadriver

import (
	"context"
	"os/exec"
)

func prepareEndpoint(context.Context, string) (string, error) { return "", ErrPlatformUnsupported }
func cleanupEndpoint(string) error                            { return ErrPlatformUnsupported }
func dialEndpoint(context.Context, string, int) (deadlineStream, error) {
	return nil, ErrPlatformUnsupported
}
func setProcessAttributes(*exec.Cmd) {}
