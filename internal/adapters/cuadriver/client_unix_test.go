//go:build darwin || linux

package cuadriver

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("CLAWDLINE_CUA_DRIVER_FIXTURE") == "1" && len(os.Args) == 6 && os.Args[1] == "serve" {
		if err := fixtureDriver(os.Args[3], os.Args[5]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fixtureDriver(socket, pidFile string) error {
	if os.Args[2] != "--socket" || os.Args[4] != "--pid-file" {
		return errors.New("driver launch flags do not match fixture")
	}
	for k, want := range map[string]string{
		"CUA_DRIVER_EMBEDDED": "1", "CUA_DRIVER_PARENT_LIVENESS_STDIN": "1",
		"CUA_DRIVER_RS_TELEMETRY_ENABLED": "0", "CUA_DRIVER_RS_UPDATE_CHECK": "0",
		"CUA_DRIVER_RS_PERMISSIONS_GATE": "0", "CUA_DRIVER_EMBEDDED_HOST_PID": strconv.Itoa(os.Getppid()),
	} {
		if os.Getenv(k) != want {
			return fmt.Errorf("%s not configured", k)
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		fixtureRequest(conn)
	}
}

func fixtureRequest(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return
	}
	var request driverRequest
	if err := json.Unmarshal(line, &request); err != nil || request.ClientKind != "cli" {
		return
	}
	var response string
	switch request.Method {
	case "list":
		response = `{"ok":true,"result":{"tools":[{"name":"list_apps","description":"fixture","input_schema":{"type":"object"},"read_only":true},{"name":"handle_unsafe_extra"},{"name":"list_apps"}]}}`
	case "call":
		if request.SessionID != "test-session" {
			response = `{"ok":false,"error":"wrong session","exit_code":64}`
			break
		}
		switch request.Name {
		case "list_apps":
			response = `{"ok":true,"result":{"content":[{"type":"text","text":"Found 2 apps."}],"structuredContent":{"apps":[1,2]}}}`
		case "get_window_state":
			response = `{"ok":true,"result":{"content":[{"type":"image","data":"dGVzdA==","mimeType":"image/png"},{"type":"text","text":"- [0] Example"}],"structuredContent":{"snapshot_id":"snap-2","elements":[]}}}`
		case "get_desktop_state":
			response = strings.Repeat("x", MaxResponseBytes+1)
		case "click":
			if string(request.Args) != `{"x":10}` {
				response = `{"ok":false,"error":"wrong args","exit_code":64}`
				break
			}
			response = `{"ok":true,"result":{"content":[{"type":"text","text":"fixture action error"}],"isError":true}}`
		case "zoom":
			// Hold the response open until the client cancels and closes its side.
			_, _ = io.Copy(io.Discard, conn)
			return
		}
	}
	_, _ = io.WriteString(conn, response+"\n")
}

func newFixtureClient(t *testing.T) *Client {
	t.Helper()
	t.Setenv("CLAWDLINE_CUA_DRIVER_FIXTURE", "1")
	t.Setenv("CUA_DRIVER_RS_TELEMETRY_ENABLED", "1")
	runtimeDir, err := os.MkdirTemp("/tmp", "clawdline-cua-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runtimeDir) })
	opts := Options{StateDir: t.TempDir(), RuntimeDir: runtimeDir}
	client := New(opts)
	client.platform = func() (Status, []string) {
		return desktopStatus("fixture", "fixture", true, true), nil
	}

	bin, err := privateDirectory(opts.StateDir, driverBinDirName)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	h := sha256.New()
	if err := writeStaged(filepath.Join(bin, "cua-driver"), 0o700, io.TeeReader(source, h)); err != nil {
		t.Fatal(err)
	}
	target := releaseTarget{
		Asset: "fixture.tar.gz", SHA256: digest([]byte("fixture archive")),
		Files: []string{"cua-driver"}, BinarySHA256: map[string]string{"cua-driver": hex.EncodeToString(h.Sum(nil))},
	}
	client.target = "fixture"
	client.manifest = releaseManifest{Version: "test", Tag: "test-fixture", Targets: map[string]releaseTarget{client.target: target}}
	receipt, err := json.Marshal(recordFor(client.manifest, client.target, target))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, installedRecordName), receipt, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.QuarantineKill(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return client
}

func TestLineProtocolAndQuarantine(t *testing.T) {
	client := newFixtureClient(t)
	dir, err := privateDirectory(client.opts.RuntimeDir, "cua")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := filepath.Join(dir, "cua.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: endpoint, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	listener.Close()

	tools, err := client.ListTools(t.Context())
	if err != nil || len(tools) != 1 || tools[0].Name != "list_apps" || !tools[0].Annotations.ReadOnlyHint ||
		string(tools[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	p := client.current
	summary, err := client.Call(t.Context(), "test-session", "list_apps", nil)
	if err != nil || len(summary.Content) != 2 || contentText(t, summary.Content[0]) != "Found 2 apps." ||
		contentText(t, summary.Content[1]) != `{"apps":[1,2]}` {
		t.Fatalf("summary = %+v, %v", summary, err)
	}
	if string(summary.Structured) != `{"apps":[1,2]}` {
		t.Fatalf("structuredContent was not kept: %s", summary.Structured)
	}
	snapshot, err := client.Call(t.Context(), "test-session", "get_window_state", nil)
	if err != nil || len(snapshot.Content) != 3 || !strings.Contains(string(snapshot.Content[0]), `"data":"dGVzdA=="`) ||
		contentText(t, snapshot.Content[2]) != "element_token for element [N] in this snapshot: snap-2:N" {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if string(snapshot.Structured) != `{"snapshot_id":"snap-2","elements":[]}` {
		t.Fatalf("a snapshot dropped its structuredContent: %s", snapshot.Structured)
	}
	mcpError, err := client.Call(t.Context(), "test-session", "click", json.RawMessage(`{"x":10}`))
	if err != nil || !mcpError.IsError || len(mcpError.Content) != 1 {
		t.Fatalf("MCP error = %+v, %v", mcpError, err)
	}
	_, err = client.Call(t.Context(), "wrong-session", "click", nil)
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.ExitCode != 64 || !errors.Is(err, ErrDriverRefused) {
		t.Fatalf("refusal = %v", err)
	}
	if _, err := client.Call(t.Context(), "test-session", "handle_unsafe_extra", nil); !errors.Is(err, ErrToolNotOffered) {
		t.Fatalf("unoffered tool error = %v", err)
	}
	if _, err := client.Call(t.Context(), "test-session", "get_desktop_state", nil); !errors.Is(err, ErrDriverProtocol) {
		t.Fatalf("oversized response error = %v", err)
	}
	if client.current != p {
		t.Fatal("calls did not reuse the same driver")
	}
	pid := p.cmd.Process.Pid
	if err := client.QuarantineKill(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("driver PID still exists: %v", err)
	}
	for _, name := range []string{"cua.sock", "cua.pid"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s remains after quarantine: %v", name, err)
		}
	}
	tools, err = client.ListTools(t.Context())
	if err != nil || len(tools) != 1 || client.current == p {
		t.Fatalf("list after quarantine = %+v, %v", tools, err)
	}
}

func TestCallDeadlineAndContention(t *testing.T) {
	client := newFixtureClient(t)
	if _, err := client.ListTools(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.Call(ctx, "test-session", "zoom", nil)
		done <- err
	}()
	for len(client.callSlot) == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if _, err := client.ListTools(t.Context()); !errors.Is(err, ErrDriverBusy) || !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("concurrent request error = %v; want busy and not delivered", err)
	}
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNotDelivered) {
		t.Fatalf("stalled call error = %v; a call that was written must stay unknown", err)
	}
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if _, err := client.Call(canceled, "test-session", "zoom", nil); !errors.Is(err, context.Canceled) || !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("a call canceled before sending = %v; want canceled and not delivered", err)
	}
	if _, err := client.ListTools(t.Context()); err != nil {
		t.Fatalf("client did not recover its call slot: %v", err)
	}
}

func TestLaunchRefusesTamperingBeforeSpawn(t *testing.T) {
	for _, test := range []string{"changed executable", "escaping symlink", "unsafe mode", "missing"} {
		t.Run(test, func(t *testing.T) {
			client := newFixtureClient(t)
			bin := filepath.Join(client.opts.StateDir, driverBinDirName)
			driver := filepath.Join(bin, "cua-driver")
			want := ErrDriverIntegrityFailed
			var err error
			switch test {
			case "changed executable":
				if _, err := client.ListTools(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := client.QuarantineKill(t.Context()); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(driver, []byte("changed"), 0o700)
			case "escaping symlink":
				outside := filepath.Join(client.opts.StateDir, "outside-driver")
				if err := os.Rename(driver, outside); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(outside, driver)
			case "unsafe mode":
				err = os.Chmod(driver, 0o777)
			case "missing":
				if err := os.Remove(filepath.Join(bin, installedRecordName)); err != nil {
					t.Fatal(err)
				}
				err = os.Remove(driver)
				want = ErrDriverMissing
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.ListTools(t.Context()); !errors.Is(err, want) || !errors.Is(err, ErrNotDelivered) || client.current != nil {
				t.Fatalf("launch = %v, process started: %t; want %v", err, client.current != nil, want)
			}
		})
	}
}

func contentText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var item struct{ Text string }
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatal(err)
	}
	return item.Text
}

// Installed answers from the files alone: it never starts the driver.
func TestInstalledReadsFilesWithoutSpawning(t *testing.T) {
	client := newFixtureClient(t)
	if !client.Installed() || client.current != nil {
		t.Fatalf("installed = %t, process started: %t", client.Installed(), client.current != nil)
	}
	if err := os.Remove(filepath.Join(client.opts.StateDir, driverBinDirName, "cua-driver")); err != nil {
		t.Fatal(err)
	}
	if client.Installed() {
		t.Fatal("a missing executable reads as installed")
	}
	empty := New(Options{StateDir: t.TempDir()})
	empty.target, empty.manifest = client.target, client.manifest
	if empty.Installed() {
		t.Fatal("an empty state directory reads as installed")
	}
}

// Clawdline's own <state>/bin directory is 0755 for PATH shims; its presence
// must not make an uninstalled driver look tampered with or block launch.
func TestPreexistingStateBinMode0755DoesNotBreakDriver(t *testing.T) {
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(state, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := New(Options{StateDir: state})
	c.platform = func() (Status, []string) {
		return desktopStatus("fixture", "fixture", true, true), nil
	}
	if c.Installed() {
		t.Fatal("fresh state with 0755 bin should report not installed")
	}
	_, err := c.ListTools(t.Context())
	if !errors.Is(err, ErrDriverMissing) {
		t.Fatalf("ListTools with 0755 <state>/bin = %v; want %v", err, ErrDriverMissing)
	}
}
