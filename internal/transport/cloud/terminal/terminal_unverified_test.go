package terminal

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type unverifiedFixture struct {
	t   *testing.T
	s   *Service
	h   *fakeTerminalHost
	svc *terminals.Service
	key domaincloud.ContentKey

	mu      sync.Mutex
	now     time.Time
	verdict cloudport.TerminalVerdict
	logs    []string
	retired int
}

func newUnverifiedFixture(t *testing.T) *unverifiedFixture {
	t.Helper()
	f := &unverifiedFixture{t: t, now: time.Now(), verdict: cloudport.TerminalAllowed}
	f.h = newFakeTerminalHost(t)
	var err error
	f.key, err = domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.h.nowFn = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
	f.h.logFn = func(format string, args ...any) {
		f.mu.Lock()
		f.logs = append(f.logs, fmt.Sprintf(format, args...))
		f.mu.Unlock()
	}
	f.h.authorityFn = func(string, bool) (cloudport.TerminalVerdict, string) {
		f.mu.Lock()
		v := f.verdict
		f.mu.Unlock()
		switch v {
		case cloudport.TerminalUnverified:
			return v, "roster unreadable"
		case cloudport.TerminalDenied:
			return v, "the account revoked the device"
		default:
			return v, ""
		}
	}
	f.h.viewerAccessFn = func(string) error {
		f.mu.Lock()
		v := f.verdict
		f.mu.Unlock()
		switch v {
		case cloudport.TerminalUnverified:
			return terminal.Refuse(terminal.CodeBusy, "roster unreadable")
		case cloudport.TerminalDenied:
			return terminal.Refuse(terminal.CodeForbidden, "the account revoked the device")
		default:
			return nil
		}
	}
	f.svc = terminals.New(nil, func(p terminals.Principal) error { return f.h.TerminalViewerAccess(p.Device) })
	f.h.terminalSvcFn = func() (*terminals.Service, error) { return f.svc, nil }
	f.s = New(f.h)
	f.s.machineIncarnation = "incarnation"
	f.s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "retire" {
			f.mu.Lock()
			f.retired++
			f.mu.Unlock()
		}
		return nil
	}
	return f
}

func (f *unverifiedFixture) setVerdict(v cloudport.TerminalVerdict) {
	f.mu.Lock()
	f.verdict = v
	f.mu.Unlock()
}

func (f *unverifiedFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *unverifiedFixture) register() *terminalConnection {
	f.mu.Lock()
	exp := f.now.Add(time.Minute)
	f.mu.Unlock()
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: f.key,
		expires: exp, receipts: receiptWindow{items: map[string][]byte{}}}
	f.s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	return c
}

func (f *unverifiedFixture) published() []map[string]any {
	f.t.Helper()
	var out []map[string]any
	for seq := uint64(0); ; seq++ {
		row, ok := f.h.Row(seq)
		if !ok {
			return out
		}
		out = append(out, openFakeReceipt(f.t, row, f.key, f.h.signer))
	}
}

func (f *unverifiedFixture) request(operation string) cloudport.TerminalInbound {
	return cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl), Sender: "viewer",
		Plaintext: []byte(`{"v":1,"type":"terminal_request","request_id":"` + testRequestID + `","connection":"` +
			testConnection + `","operation":"` + operation + `"}`)}
}

func TestUnreadableRosterRefusesARequestAsBusyNotForbidden(t *testing.T) {
	f := newUnverifiedFixture(t)
	c := f.register()
	f.setVerdict(cloudport.TerminalUnverified)
	f.s.handleTerminal(context.Background(), f.request("list"))
	got := f.published()
	if len(got) != 1 || got[0]["type"] != "terminal_receipt" || got[0]["error"] != string(terminal.CodeBusy) {
		t.Fatalf("request during an unreadable roster: %v", got)
	}
	f.s.terminals.mu.Lock()
	denied := c.denied
	f.s.terminals.mu.Unlock()
	if denied || f.s.getTerminalConnection("viewer", testConnection) != c {
		t.Fatal("an unverified request closed the connection as if it were revoked")
	}
}

func TestUnreadableRosterAnswersAnOpenWithARetryableReceipt(t *testing.T) {
	f := newUnverifiedFixture(t)
	f.setVerdict(cloudport.TerminalUnverified)
	f.s.handleTerminal(context.Background(), cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
		Sender: "viewer", Plaintext: []byte(`{"v":1,"type":"terminal_request","request_id":"` + testRequestID +
			`","connection":"` + testConnection + `","operation":"open_connection","key_id":"` + testKeyID +
			`","key":"` + base64.StdEncoding.EncodeToString(f.key.Bytes()) + `"}`)})
	got := f.published()
	if len(got) != 1 || got[0]["type"] != "terminal_receipt" || got[0]["status"] != "refused" ||
		got[0]["error"] != string(terminal.CodeBusy) {
		t.Fatalf("open during an unreadable roster: %v", got)
	}
	g := newUnverifiedFixture(t)
	g.setVerdict(cloudport.TerminalDenied)
	g.s.handleTerminal(context.Background(), cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
		Sender: "viewer", Plaintext: []byte(`{"v":1,"type":"terminal_request","request_id":"` + testRequestID +
			`","connection":"` + testConnection + `","operation":"open_connection","key_id":"` + testKeyID +
			`","key":"` + base64.StdEncoding.EncodeToString(g.key.Bytes()) + `"}`)})
	if got := g.published(); len(got) != 0 {
		t.Fatalf("a revoked viewer was answered: %v", got)
	}
}

func TestSweepPausesAnUnverifiedConnectionAndRetiresItWithoutRevoking(t *testing.T) {
	f := newUnverifiedFixture(t)
	c := f.register()
	f.setVerdict(cloudport.TerminalUnverified)
	f.s.sweepTerminalConnections()
	if got := f.published(); len(got) != 0 {
		t.Fatalf("an unreadable roster sent the viewer %v", got)
	}
	f.s.terminals.mu.Lock()
	denied := c.denied
	f.s.terminals.mu.Unlock()
	if denied || f.s.getTerminalConnection("viewer", testConnection) != c {
		t.Fatal("the sweep treated an unreadable roster as a revocation")
	}
	if err := f.s.sendTerminalFrame(context.Background(), f.svc, terminals.Principal{Device: "viewer", Cloud: true},
		c, terminal.NewID(), terminal.Frame{Rev: "r", Cols: 1, Rows: 1, Lines: []string{"x"}}); err != terminals.ErrFrameDeferred {
		t.Fatalf("a frame during an unreadable roster: %v", err)
	}
	if got := f.published(); len(got) != 0 {
		t.Fatalf("an unverified frame published %v", got)
	}
	f.setVerdict(cloudport.TerminalAllowed)
	f.advance(CloudTerminalUnverifiedRetireSecondsLimit*time.Second - time.Second)
	f.s.sweepTerminalConnections()
	f.setVerdict(cloudport.TerminalUnverified)
	f.advance(2 * time.Second)
	f.s.sweepTerminalConnections()
	f.advance(CloudTerminalUnverifiedRetireSecondsLimit*time.Second - time.Second)
	f.s.sweepTerminalConnections()
	if f.s.getTerminalConnection("viewer", testConnection) != c {
		t.Fatal("the unverified bound was not restarted by a verified sweep")
	}
	f.advance(time.Second)
	f.s.sweepTerminalConnections()
	if f.s.getTerminalConnection("viewer", testConnection) != nil {
		t.Fatal("a connection stayed registered past the unverified bound")
	}
	if got := f.published(); len(got) != 0 {
		t.Fatalf("retiring an unverified connection told the viewer %v", got)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		retired := f.retired
		f.mu.Unlock()
		if retired > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the relay registration was not retired")
}

func TestSweepRevokesOnAFreshRosterThatSaysNo(t *testing.T) {
	f := newUnverifiedFixture(t)
	c := f.register()
	f.setVerdict(cloudport.TerminalDenied)
	f.s.sweepTerminalConnections()
	got := f.published()
	if len(got) != 1 || got[0]["type"] != "terminal_notice" || got[0]["code"] != "terminal_access_revoked" {
		t.Fatalf("a fresh roster revocation: %v", got)
	}
	f.s.terminals.mu.Lock()
	denied := c.denied
	f.s.terminals.mu.Unlock()
	if !denied {
		t.Fatal("input stayed open after a fresh denial")
	}
	f.s.handleTerminal(context.Background(), f.request("list"))
	if got := f.published(); len(got) != 2 || got[1]["error"] != string(terminal.CodeForbidden) {
		t.Fatalf("a request after a fresh denial: %v", got)
	}
}

func TestABusyRefusalSaysWhyInTheLog(t *testing.T) {
	busyLine := func(f *unverifiedFixture, want string) {
		t.Helper()
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, line := range f.logs {
			if strings.Contains(line, "cloud terminal: refused ") && strings.Contains(line, want) {
				return
			}
		}
		t.Fatalf("no busy line saying %q in %q", want, f.logs)
	}

	f := newUnverifiedFixture(t)
	f.register()
	f.setVerdict(cloudport.TerminalUnverified)
	f.s.handleTerminal(context.Background(), f.request("list"))
	busyLine(f, "op=list viewer=viewer why=access unverified")

	g := newUnverifiedFixture(t)
	g.s.terminals.mu.Lock()
	if g.s.terminals.connections == nil {
		g.s.terminals.connections = map[string]*terminalConnection{}
	}
	for i := 0; i < CloudTerminalViewerConnectionsLimit; i++ {
		id := fmt.Sprintf("held-%d", i)
		g.s.terminals.connections[terminalConnectionID("viewer", id)] = &terminalConnection{viewer: "viewer", id: id}
	}
	g.s.terminals.mu.Unlock()
	g.s.handleTerminal(context.Background(), cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
		Sender: "viewer", Plaintext: []byte(`{"v":1,"type":"terminal_request","request_id":"` + testRequestID +
			`","connection":"` + testConnection + `","operation":"open_connection","key_id":"` + testKeyID +
			`","key":"` + base64.StdEncoding.EncodeToString(g.key.Bytes()) + `"}`)})
	if got := g.published(); len(got) != 1 || got[0]["error"] != "terminal_connections_full" {
		t.Fatalf("a third connection for one viewer: %v", got)
	}
	busyLine(g, fmt.Sprintf("op=open_connection viewer=viewer why=connections full: %d of %d for this viewer",
		CloudTerminalViewerConnectionsLimit, CloudTerminalViewerConnectionsLimit))
}
