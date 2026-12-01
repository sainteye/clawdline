package computerbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

type fakeDriver struct {
	mu      sync.Mutex
	calls   []computer.CallRequest
	n       atomic.Int64
	block   chan struct{}
	started chan struct{}
	fail    error
	result  map[string]string
	killed  atomic.Int64
	gen     uint64
	state   computer.DriverState
}

func newDriver() *fakeDriver {
	return &fakeDriver{state: computer.DriverRunning, gen: 1, result: map[string]string{
		"list_apps":        `{"apps":[{"app_id":"com.ok","name":"OK","pid":10},{"app_id":"com.no","name":"No","pid":11}]}`,
		"list_windows":     `{"windows":[{"window_id":"w1","app_id":"com.ok","pid":10},{"window_id":"w2","app_id":"com.no","pid":11}]}`,
		"get_window_state": `{"snapshot_id":"s1","capture_id":"c1","window_id":"w1"}`,
	}}
}

func (d *fakeDriver) ListTools(context.Context) ([]string, error) { return computer.AllowedTools, nil }
func (d *fakeDriver) Close() error                                { return nil }
func (d *fakeDriver) QuarantineKill(context.Context) error        { d.killed.Add(1); return nil }
func (d *fakeDriver) Status(context.Context) computer.DriverStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return computer.DriverStatus{State: d.state, Generation: d.gen}
}
func (d *fakeDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	d.n.Add(1)
	d.mu.Lock()
	d.calls = append(d.calls, req)
	block, started, fail := d.block, d.started, d.fail
	res := d.result[req.Tool]
	d.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return computer.CallResponse{}, ctx.Err()
		}
	}
	if fail != nil {
		return computer.CallResponse{}, fail
	}
	if res == "" {
		res = `{"ok":true}`
	}
	return computer.CallResponse{Result: json.RawMessage(res)}, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type failFS struct {
	osFS
	mu         sync.Mutex
	failWrite  bool
	failAppend bool
}

func (f *failFS) set(write, appendFail bool) {
	f.mu.Lock()
	f.failWrite, f.failAppend = write, appendFail
	f.mu.Unlock()
}
func (f *failFS) WriteFileAtomic(p string, b []byte) error {
	f.mu.Lock()
	w := f.failWrite
	f.mu.Unlock()
	if w {
		return errors.New("disk full")
	}
	return f.osFS.WriteFileAtomic(p, b)
}
func (f *failFS) AppendFile(p string, b []byte) error {
	f.mu.Lock()
	a := f.failAppend
	f.mu.Unlock()
	if a {
		return errors.New("disk full")
	}
	return f.osFS.AppendFile(p, b)
}

var (
	alice = computer.Actor{Kind: computer.ActorSession, ID: "alice", DisplayName: "Alice Session"}
	bob   = computer.Actor{Kind: computer.ActorSession, ID: "bob"}
	bot   = computer.Actor{Kind: computer.ActorBot, ID: "bot1"}
)

type env struct {
	b   *Bridge
	d   *fakeDriver
	c   *clock
	fs  *failFS
	dir string
	bot computer.BotPolicy
}

func newEnv(t *testing.T, mutate func(*Options)) *env {
	t.Helper()
	e := &env{d: newDriver(), c: &clock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, fs: &failFS{}, dir: t.TempDir(),
		bot: computer.BotPolicy{Enabled: true}}
	opts := Options{StateDir: e.dir, Driver: e.d, Now: e.c.now, FS: e.fs, LockWait: 200 * time.Millisecond,
		CallTimeout: 2 * time.Second, Platform: Platform{BackgroundPixelVerified: true},
		BotPolicy: func(string) (computer.BotPolicy, bool) { return e.bot, true }}
	if mutate != nil {
		mutate(&opts)
	}
	e.b = New(opts)
	return e
}

func (e *env) enable(t *testing.T, mode computer.AppPolicyMode, apps ...string) {
	t.Helper()
	if apps == nil {
		apps = []string{}
	}
	if err := e.b.UpdateSettings(computer.Settings{Enabled: true, AppPolicyMode: mode, AllowedApps: apps}); err != nil {
		t.Fatal(err)
	}
}

func call(e *env, a computer.Actor, tool, args string) (Result, error) {
	return e.b.Call(context.Background(), a, tool, json.RawMessage(args))
}

func wantCode(t *testing.T, err error, code computer.RefusalCode) {
	t.Helper()
	if computer.CodeOf(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
