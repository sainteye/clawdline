//go:build !unix

package projectassistantacp

import "os"

func acquireRuntimeLeaseLock(_ *os.File) (locked bool, supported bool, err error) {
	return false, false, nil
}

func releaseRuntimeLeaseLock(_ *os.File) {}
