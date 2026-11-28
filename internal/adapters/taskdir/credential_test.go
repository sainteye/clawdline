package taskdir

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const credentialTestID = "cad00000-0000-4000-8000-000000000000"

func credentialFixture(t *testing.T, root Root, id, secret string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(secret))
	dir, err := root.Write(Brief{Protocol: 1, TaskID: id, CredentialSHA256: hex.EncodeToString(sum[:])}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.WriteCredential(id, secret); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCredentialIsPrivateExclusiveAndBoundToItsTask(t *testing.T) {
	root := New(t.TempDir())
	secret := strings.Repeat("5a", 32)
	dir := credentialFixture(t, root, credentialTestID, secret)
	path := filepath.Join(dir, credentialName)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() ||
		runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credential is not a private regular file: %v %v", info, err)
	}
	if err := root.WriteCredential(credentialTestID, strings.Repeat("ca", 32)); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("a second writer replaced the credential: %v", err)
	}
	if id, got, err := LoadCredential(dir); err != nil || id != credentialTestID || got != secret {
		t.Fatalf("the original task cannot authenticate: %v", err)
	}
	other := credentialFixture(t, root, "cad00000-0000-4000-8000-000000000001", secret)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("revoked credential was accepted: %v", err)
	}
	if err := os.Rename(filepath.Join(other, credentialName), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("another task's credential was accepted: %v", err)
	}
}

func TestCredentialRefusesFileAndDirectorySymlinks(t *testing.T) {
	root := New(t.TempDir())
	secret := strings.Repeat("5a", 32)
	dir := credentialFixture(t, root, credentialTestID, secret)
	alias := filepath.Join(t.TempDir(), credentialTestID)
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	if _, _, err := LoadCredential(alias); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("symlink directory accepted: %v", err)
	}
	path := filepath.Join(dir, credentialName)
	target := filepath.Join(dir, "another-file")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredential(dir); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("symlink credential accepted: %v", err)
	}
}
