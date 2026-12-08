package daemon

import ()

import (
	"context"
	"github.com/sainteye/clawdline/internal/config"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"

	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/install"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/contract"
)

func cloudDiskSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = string(b)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCloudUpdateRealHTTPHealthAndManagement(t *testing.T) {
	for _, healthy := range []bool{true, false} {
		t.Run(map[bool]string{true: "accepted", false: "wrong_stamp_rollback"}[healthy], func(t *testing.T) {
			dir := t.TempDir()
			serverDeps, err := New(config.Config{Dir: dir, Host: "127.0.0.1", Port: 7757})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = serverDeps.Close()
				_ = Store(serverDeps).Close()
			})
			local, _, err := serverDeps.CloudCredentials()
			if err != nil {
				t.Fatal(err)
			}
			defer httptransport.SetCloudLine(dir, nil)
			layout := install.NewLayout(filepath.Join(t.TempDir(), "install"), filepath.Join(t.TempDir(), "bin"))
			oldCommit, newCommit := strings.Repeat("a", 40), strings.Repeat("b", 40)
			write := func(path string, value any) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				b, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for name, commit := range map[string]string{"v2.0.0": oldCommit, "v2.0.1": newCommit} {
				write(filepath.Join(layout.ReleaseDir(name), "clawdline"), "synthetic executable")
				write(filepath.Join(layout.ReleaseDir(name), "dist", "BUILD.json"), map[string]string{"stamp": commit, "version": name})
			}
			if err := layout.SwitchCurrent("v2.0.1"); err != nil {
				t.Fatal(err)
			}
			web := t.TempDir()
			if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html><title>Synthetic console</title>"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CLAWDLINE_NEXT_WEB", web)
			write(filepath.Join(web, "BUILD.json"), map[string]string{"stamp": newCommit, "version": "v2.0.1"})
			server := httptest.NewServer(serverDeps.Handler())
			defer server.Close()
			_, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			port, _ := strconv.Atoi(portText)
			if err := install.WriteServiceFile(dir, install.ServiceFile{Supervisor: "systemd", Name: "synthetic.service", Root: layout.Root, Port: port}); err != nil {
				t.Fatal(err)
			}
			env := updater.Env{Layout: layout, StateDir: dir, GOOS: "linux", Poll: time.Millisecond, HealthWait: 100 * time.Millisecond}
			write(filepath.Join(env.UpdateDir(), "pending.json"), updater.Pending{From: "v2.0.0", To: "v2.0.1", FromCommit: oldCommit, ToCommit: newCommit, Phase: "switch", Deadline: time.Now().Add(time.Hour)})
			write(filepath.Join(env.UpdateDir(), "status.json"), contract.UpdateApply{State: contract.UpdateApplyStateRestarting, From: "v2.0.0", To: "v2.0.1"})
			ready := env.CloudAdmission(filepath.Join(layout.ReleaseDir("v2.0.1"), "clawdline"), updater.Served{Version: "v2.0.1", Commit: newCommit})
			httptransport.SetCloudUnavailable(dir)
			ask := func(path, body string) (int, string) {
				t.Helper()
				method := http.MethodGet
				if body != "" {
					method = http.MethodPost
				}
				req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+local)
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				b, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return resp.StatusCode, string(b)
			}
			restarts := 0
			env.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
				if name != "systemctl" || !strings.Contains(strings.Join(args, " "), "restart") {
					return nil, nil
				}
				restarts++
				if ready() {
					t.Fatal("Cloud admitted before real HTTP health acceptance")
				}
				baseline := cloudDiskSnapshot(t, dir)
				status, body := ask("/v1/cloud/devices/revoke", `{"device":"viewer"}`)
				if status != 503 || !strings.Contains(body, "cloud_runtime_unavailable") {
					t.Fatalf("pending revoke: %d %s", status, body)
				}
				if status, _ := ask("/", ""); status != 200 {
					t.Fatalf("pending console health: %d", status)
				}
				if !reflect.DeepEqual(baseline, cloudDiskSnapshot(t, dir)) {
					t.Fatal("pending HTTP management wrote disk")
				}
				current, _ := layout.CurrentRelease()
				stamp, version := newCommit, "v2.0.1"
				if !healthy {
					stamp = strings.Repeat("c", 40)
				}
				if current == "v2.0.0" {
					stamp, version = oldCommit, "v2.0.0"
				}
				write(filepath.Join(web, "BUILD.json"), map[string]string{"stamp": stamp, "version": version})
				return nil, nil
			}
			if err := env.Finish(context.Background()); err != nil {
				t.Fatal(err)
			}
			if ready() != healthy {
				t.Fatalf("after real HTTP acceptance: ready=%v healthy=%v", ready(), healthy)
			}
			a, err := env.ReadApply()
			if err != nil {
				t.Fatal(err)
			}
			want := contract.UpdateApplyStateHealthy
			if !healthy {
				want = contract.UpdateApplyStateRolledBack
			}
			if a.State != want {
				t.Fatalf("receipt: %+v", a)
			}
			t.Logf("real HTTP / and /BUILD.json: healthy=%v restarts=%d receipt=%s candidate Cloud admitted=%v; pending revoke HTTP 503 without mutation", healthy, restarts, a.State, ready())
		})
	}
}
