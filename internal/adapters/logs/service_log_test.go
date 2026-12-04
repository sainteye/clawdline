package logs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRotateServiceLogOnStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix service.log rotation")
	}
	state := t.TempDir()
	logPath := ServiceLogPath(state)
	prevPath := filepath.Join(state, "service.previous.log")

	// Missing log is a no-op.
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || rotated {
		t.Fatalf("missing log: rotated=%v err=%v", rotated, err)
	}

	// Below limit is left untouched.
	if err := os.WriteFile(logPath, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || rotated {
		t.Fatalf("below limit: rotated=%v err=%v", rotated, err)
	}

	// At or above limit rotates to service.previous.log and creates fresh empty service.log.
	if err := os.WriteFile(logPath, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || !rotated {
		t.Fatalf("above limit: rotated=%v err=%v", rotated, err)
	}
	prevInfo, err := os.Stat(prevPath)
	if err != nil || prevInfo.Size() != 2048 {
		t.Fatalf("service.previous.log size mismatch: info=%v err=%v", prevInfo, err)
	}
	curInfo, err := os.Stat(logPath)
	if err != nil || curInfo.Size() != 0 {
		t.Fatalf("fresh service.log should be empty: info=%v err=%v", curInfo, err)
	}

	// Symlink service.log is refused without touching target.
	outside := filepath.Join(t.TempDir(), "outside.log")
	if err := os.WriteFile(outside, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(logPath)
	if err := os.Symlink(outside, logPath); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || rotated {
		t.Fatalf("symlink should not rotate: rotated=%v err=%v", rotated, err)
	}
	if st, err := os.Stat(outside); err != nil || st.Size() != 2048 {
		t.Fatalf("symlink target was modified: %v %v", st, err)
	}
}
