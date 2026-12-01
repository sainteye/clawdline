package cuadriver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestPinnedDarwinDriverSmoke uses the exact official archive provided by the
// operator to exercise native startup without opening apps or requesting grants.
func TestPinnedDarwinDriverSmoke(t *testing.T) {
	archive := os.Getenv("CLAWDLINE_CUA_DARWIN_ARCHIVE")
	if archive == "" {
		t.Skip("set CLAWDLINE_CUA_DARWIN_ARCHIVE to the pinned release archive")
	}
	archive, err := filepath.Abs(archive)
	if err != nil {
		t.Fatal(err)
	}
	const target = "darwin"
	manifest := pinnedRelease()
	asset := manifest.Targets[target].Asset
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+manifest.Tag+"/"+asset {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, archive)
	}))
	defer server.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	runtimeDir, err := os.MkdirTemp("/tmp", "clawdline-cua-smoke-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtimeDir)
	state := t.TempDir()
	if err := Install(t.Context(), InstallOptions{StateDir: state, BaseURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	client := New(Options{StateDir: state, RuntimeDir: runtimeDir})
	t.Cleanup(func() {
		if err := client.QuarantineKill(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tools, err := client.ListTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) == 0 {
		t.Fatal("pinned native driver returned no allowlisted tools")
	}
	pid := client.current.cmd.Process.Pid
	if err := client.QuarantineKill(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("driver PID still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, "cua", "cua.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket was not removed: %v", err)
	}
	t.Logf("%s verified from official archive, returned %d allowed tools, and exited after quarantine", manifest.Tag, len(tools))
}
