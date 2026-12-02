//go:build !darwin

package cuadriver

func screenLocked() bool { return false }
