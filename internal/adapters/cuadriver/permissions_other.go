//go:build !darwin

package cuadriver

import "context"

func requestPermissions(context.Context, Permission) error {
	return ErrPlatformUnsupported
}
