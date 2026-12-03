//go:build !darwin && !linux && !windows

package agentdesktop

import (
	"io"
	"os"
)

func verifyDirectory(string, bool) error                      { return ErrPlatformUnsupported }
func verifyFileTrust(*os.File, os.FileInfo, bool, bool) error { return ErrPlatformUnsupported }
func lockFile(string) (io.Closer, error)                      { return nil, ErrPlatformUnsupported }
func replaceFile(string, string) error                        { return ErrPlatformUnsupported }
func syncDirectory(string) error                              { return ErrPlatformUnsupported }
