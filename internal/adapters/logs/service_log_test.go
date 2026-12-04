package logs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRotateServiceLogOnStartupSkipsDetachedAndSymlink(t *testing.T) {
	state := t.TempDir()
	logPath := ServiceLogPath(state)

	// Missing log is a no-op.
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || rotated {
		t.Fatalf("missing log: rotated=%v err=%v", rotated, err)
	}

	// Detached process whose stdout/stderr are not attached to service.log must
	// never rename another running daemon's service.log.
	if err := os.WriteFile(logPath, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateServiceLogOnStartup(state, 1024); err != nil || rotated {
		t.Fatalf("detached process must not rotate service.log: rotated=%v err=%v", rotated, err)
	}
	if st, err := os.Stat(logPath); err != nil || st.Size() != 2048 {
		t.Fatalf("detached call modified service.log: %v %v", st, err)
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
