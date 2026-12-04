package logs

import "path/filepath"

// ServiceLogRotateBytesLimit is the size threshold at which Unix daemon
// startup rotates <state>/service.log to service.previous.log.
const ServiceLogRotateBytesLimit int64 = 10 << 20

// ServiceLogPath returns the LaunchAgent/service log path under stateDir.
func ServiceLogPath(stateDir string) string {
	return filepath.Join(stateDir, "service.log")
}

// RotateServiceLogOnStartup rotates <stateDir>/service.log to
// service.previous.log when it is a regular non-symlink file at or above
// limitBytes, and on Unix redirects any stdout/stderr descriptors pointing at
// the rotated file to the fresh service.log.
func RotateServiceLogOnStartup(stateDir string, limitBytes int64) (bool, error) {
	if stateDir == "" || limitBytes <= 0 {
		return false, nil
	}
	return rotateServiceLogPlatform(stateDir, limitBytes)
}
