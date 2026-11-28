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

// A read that failed is asked again; a credential that is gone or replaced by
// a link is final. Neither authenticates.
func TestCredentialSeparatesAnUnreadablePassFromAMissingCredential(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	secret := strings.Repeat("5a", 32)
	dir := credentialFixture(t, New(t.TempDir()), credentialTestID, secret)
	path := filepath.Join(dir, credentialName)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnreadable) {
		t.Fatalf("an unopenable credential answered %v, want unreadable", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, got, err := LoadCredential(dir); err != nil || got != secret {
		t.Fatalf("the next read answered %q, %v", got, err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("a credential replaced by a link answered %v, want unavailable", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("a removed credential answered %v, want unavailable", err)
	}
}
