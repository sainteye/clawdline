package cloud

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type unverifiedFixture struct {
	t     *testing.T
	l     *Link
	mu    sync.Mutex
	now   time.Time
	fail  bool
	row   adaptercloud.RosterDevice
	reads int
	logs  []string
}

func newUnverifiedFixture(t *testing.T) *unverifiedFixture {
	t.Helper()
	f := &unverifiedFixture{t: t, now: time.Now()}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.row = adaptercloud.RosterDevice{ID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub), Caps: []string{"send_prompt"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reads++
		fail, row := f.fail, f.row
		f.mu.Unlock()
		if fail {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []adaptercloud.RosterDevice{row}})
	}))
	t.Cleanup(server.Close)
	pins := adaptercloud.NewPinnedStore(t.TempDir())
	if err := pins.Pin("account", domaincloud.PinnedDevice{DeviceID: "viewer", PublicKey: f.row.PublicKey}); err != nil {
		t.Fatal(err)
	}
	file := nextconfig.Open(t.TempDir())
	if _, err := file.Set(map[string]any{domaincloud.KeyEnabled: true}); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
	f.l = &Link{
		readSettings: testReadSettingsFile(file),
		settings:     cloudport.Settings{Enabled: true},
		pinned:       wrapTestPinned(pins),
		roster:       wrapTestRoster(adaptercloud.NewRoster(server.URL, "credential", clock)),
		identity:     cloudport.Identity{MachineID: "machine"},
		opts: LinkOptions{
			Now: clock,
			Log: func(format string, args ...any) {
				f.mu.Lock()
				f.logs = append(f.logs, fmt.Sprintf(format, args...))
				f.mu.Unlock()
			},
		},
	}
	return f
}

func (f *unverifiedFixture) set(fn func(f *unverifiedFixture)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

func (f *unverifiedFixture) advance(d time.Duration) {
	f.set(func(f *unverifiedFixture) { f.now = f.now.Add(d) })
}

func TestUnreadableRosterIsUnverifiedAndAFreshNoIsADenial(t *testing.T) {
	f := newUnverifiedFixture(t)
	if err := f.l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("a pinned viewer was refused: %v", err)
	}
	f.set(func(f *unverifiedFixture) { f.fail = true })
	f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	if code, _ := terminal.CodeOf(f.l.TerminalViewerAccess("viewer")); code != terminal.CodeBusy {
		t.Fatalf("an unreadable roster answered %q, want %q", code, terminal.CodeBusy)
	}
	f.set(func(f *unverifiedFixture) { f.fail = false })
	f.advance(CloudTerminalRosterRetrySecondsLimit * time.Second)
	if err := f.l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("a recovered roster still refused: %v", err)
	}
	f.set(func(f *unverifiedFixture) { f.row.Caps = []string{"read_sessions"} })
	f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	if err := f.l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("a legacy read-only viewer was refused: %v", err)
	}
	revoked := "2026-10-06T00:00:00Z"
	f.set(func(f *unverifiedFixture) { f.row.RevokedAt = &revoked })
	f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	if code, _ := terminal.CodeOf(f.l.TerminalViewerAccess("viewer")); code != terminal.CodeForbidden {
		t.Fatalf("a fresh roster revocation answered %q, want %q", code, terminal.CodeForbidden)
	}
	f.set(func(f *unverifiedFixture) { f.row.RevokedAt = nil; f.fail = true })
	f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	if _, err := f.l.pinned.Revoke("viewer", time.Now()); err != nil {
		t.Fatal(err)
	}
	if code, _ := terminal.CodeOf(f.l.TerminalViewerAccess("viewer")); code != terminal.CodeForbidden {
		t.Fatalf("a locally revoked viewer answered %q, want %q", code, terminal.CodeForbidden)
	}
}

func TestRosterFailureIsLoggedOncePerStreak(t *testing.T) {
	f := newUnverifiedFixture(t)
	f.set(func(f *unverifiedFixture) { f.fail = true })
	for i := 0; i < 3; i++ {
		_ = f.l.TerminalViewerAccess("viewer")
		f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	}
	count := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, line := range f.logs {
			if strings.Contains(line, "terminal") && strings.Contains(line, "roster") && strings.Contains(line, "503") {
				n++
			}
		}
		return n
	}
	if n := count(); n != 1 {
		f.mu.Lock()
		t.Fatalf("three failed reads logged %d times, want once: %q", n, f.logs)
	}
	f.set(func(f *unverifiedFixture) { f.fail = false })
	_ = f.l.TerminalViewerAccess("viewer")
	f.set(func(f *unverifiedFixture) { f.fail = true })
	f.advance(CloudTerminalRosterRefreshLimit * time.Second)
	_ = f.l.TerminalViewerAccess("viewer")
	if n := count(); n != 2 {
		f.mu.Lock()
		t.Fatalf("a second failure streak logged %d lines in all, want 2: %q", n, f.logs)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, line := range f.logs {
		if strings.Contains(line, "credential") {
			t.Fatalf("the log line carried the machine credential: %q", line)
		}
	}
}
