//go:build !darwin && !linux && !windows

package cuadriver

func inspectPlatform() (Status, []string) {
	return unsupportedPlatform(), nil
}
