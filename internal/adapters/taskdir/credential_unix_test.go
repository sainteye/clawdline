//go:build unix

package taskdir

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCredentialRejectsExposedPermissionsAndFIFO(t *testing.T) {
	dir := credentialFixture(t, New(t.TempDir()), credentialTestID, strings.Repeat("5a", 32))
	path := filepath.Join(dir, credentialName)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("exposed credential accepted: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := LoadCredential(dir)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCredentialUnavailable) {
			t.Fatalf("FIFO credential accepted: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO credential blocked the CLI")
	}
}
