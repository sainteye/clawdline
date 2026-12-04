//go:build unix

package logs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRotateServiceLogUnixRotatesAboveLimit(t *testing.T) {
	state := t.TempDir()
	logPath := ServiceLogPath(state)
	prevPath := filepath.Join(state, "service.previous.log")

	if err := os.WriteFile(logPath, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := rotateServiceLogUnix(state, 1024, false); err != nil || rotated {
		t.Fatalf("below limit: rotated=%v err=%v", rotated, err)
	}

	if err := os.WriteFile(logPath, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := rotateServiceLogUnix(state, 1024, false); err != nil || !rotated {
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
}
