package cloud

import (
	"context"
	"crypto/rand"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

// nobodyWatching is a relay with no viewer socket: every publication is
// acknowledged with a fan-out of zero, as the receipt does in production.
func nobodyWatching(p *Publisher, out *collector) {
	p.Publish = func(ctx context.Context, o Outbound) error {
		_ = out.publish(ctx, o)
		p.Acked(o.Channel, 0)
		return nil
	}
}

func countedSessions(p *Publisher, builds *atomic.Int32) {
	p.Sessions = func(context.Context) ([]byte, bool) {
		builds.Add(1)
		return []byte(completeScan), true
	}
}

// With nobody connected, a pass builds no Session list and sends no row; the
// descriptor still goes out on its heartbeat, and the first viewer heard from
// gets every row again on the next pass.
func TestAPublisherNobodyWatchesKeepsOnlyTheDescriptorHeartbeat(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Now = func() time.Time { return at }
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx := context.Background()

	p.firstPass(ctx)
	if builds.Load() != 1 || !strings.Contains(strings.Join(out.channels(), " "), "ss/mac-01/") {
		t.Fatalf("the first pass built %d lists and published %v", builds.Load(), out.channels())
	}
	if p.Watched() {
		t.Fatal("every receipt fanned out to nobody, yet the publisher believes it is watched")
	}
	out.reset()

	// Five minutes of passes: the list is built only by the probe, once per
	// UnwatchedProbe instead of once per SnapshotInterval.
	window := Heartbeat + time.Minute
	for elapsed := time.Duration(0); elapsed < window; elapsed += SnapshotInterval {
		at = at.Add(SnapshotInterval)
		p.Pass(ctx)
	}
	probes := int32(window / UnwatchedProbe)
	if n := builds.Load() - 1; n < probes-1 || n > probes {
		t.Fatalf("an unwatched publisher built the Session list %d more times in %s; want about %d probes, not %d passes",
			n, window, probes, window/SnapshotInterval)
	}
	out.reset()

	// A viewer is heard from: the next pass states everything again.
	before := builds.Load()
	p.Seen("phone-01")
	at = at.Add(SnapshotInterval)
	p.Pass(ctx)
	got := strings.Join(out.channels(), " ")
	if builds.Load() != before+1 || !strings.Contains(got, "orch/mac-01") || !strings.Contains(got, "ss/mac-01/") || !strings.Contains(got, InventorySessionID) {
		t.Fatalf("after a viewer was heard from: %d builds, published %q", builds.Load(), got)
	}
}

// A page that connects after a long idle period asks `sessions.snapshot`
// first, and is answered at once with a list built then and every row on its
// channel before the answer names them.
func TestAPageConnectingAfterAnIdlePeriodGetsACompleteSnapshotAtOnce(t *testing.T) {
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Every = 20 * time.Millisecond
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = p.Run(ctx); close(done) }()
	waitFor(t, "the first pass", func() bool { return builds.Load() == 1 && !p.Watched() })
	// Many idle passes.
	time.Sleep(15 * p.Every)
	if n := builds.Load(); n != 1 {
		t.Fatalf("idle passes built the Session list %d more times", n-1)
	}
	out.reset()

	asked := time.Now()
	stated, refusal := p.SnapshotFrom(ctx, "phone-01", true)
	waited := time.Since(asked)
	if refusal != nil {
		t.Fatalf("refused: %+v", *refusal)
	}
	if strings.Join(stated.IDs, ",") != "%19" || !stated.Complete {
		t.Fatalf("answered %+v", stated)
	}
	if waited > time.Second {
		t.Fatalf("the snapshot waited %s", waited)
	}
	if builds.Load() != 2 {
		t.Fatalf("the snapshot was answered from %d builds, want one built for it", builds.Load()-1)
	}
	got := strings.Join(out.channels(), " ")
	for _, want := range []string{"orch/mac-01", "s/mac-01/%2519", "ss/mac-01/", "s/mac-01/" + InventorySessionID} {
		if !strings.Contains(got, want) {
			t.Fatalf("before the answer the machine published %q, missing %s", got, want)
		}
	}
	cancel()
	<-done
}

// A fan-out of zero can be the relay's mistake while a phone is connected. The
// probe still makes a full pass every UnwatchedProbe, so a row that changed is
// sent within that, not only at the next heartbeat.
func TestAnUnwatchedPublisherStillSendsAChangedRowWithinOneProbe(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	out := &collector{}
	var builds atomic.Int32
	p := newPublisher(&fixedRouter{body: completeScan}, out)
	p.Now = func() time.Time { return at }
	countedSessions(p, &builds)
	nobodyWatching(p, out)
	ctx := context.Background()
	p.firstPass(ctx)
	at = at.Add(SnapshotInterval)
	p.Pass(ctx)
	if p.Watched() {
		t.Fatal("every receipt fanned out to nobody, yet the publisher believes it is watched")
	}
	changed := strings.Replace(completeScan, `"tty":"ttys001"`, `"tty":"ttys009"`, 1)
	if changed == completeScan {
		t.Fatal("the fixture has no row to change")
	}
	p.Sessions = func(context.Context) ([]byte, bool) {
		builds.Add(1)
		return []byte(changed), true
	}
	out.reset()
	sent := false
	for elapsed := time.Duration(0); elapsed <= UnwatchedProbe && !sent; elapsed += SnapshotInterval {
		at = at.Add(SnapshotInterval)
		p.Pass(ctx)
		for _, ch := range out.channels() {
			// The fixture's change is in the full row (s/); a status change
			// would ride ss/. Either is the probe's full pass reaching out.
			if (strings.HasPrefix(ch, "s/mac-01/") || strings.HasPrefix(ch, "ss/mac-01/")) &&
				!strings.HasSuffix(ch, InventorySessionID) {
				sent = true
			}
		}
	}
	if !sent {
		t.Fatalf("a changed row was not sent within %s while the relay answered nobody; published %v",
			UnwatchedProbe, out.channels())
	}
}

func TestMayHaveSessionViewerUsesFreshEvidenceForTheTarget(t *testing.T) {
	now := time.Now()
	p := &Publisher{MachineID: "machine", Now: func() time.Time { return now }}
	const maxAge = 2 * time.Minute
	watching := func() bool { return p.mayHaveSessionViewer("target", maxAge) }
	if !watching() {
		t.Fatal("the relay has not reported an audience")
	}
	p.Acked("ss/machine/target", 0)
	if watching() {
		t.Fatal("a fresh empty machine audience rules out a relay viewer")
	}
	now = now.Add(time.Second)
	p.Acked("ss/machine/target", 1)
	p.richRowAcked("s/machine/other", 1, 0)
	if !watching() {
		t.Fatal("another Session's receipt cannot establish absence")
	}
	p.richRowAcked("s/machine/target", 2, 0)
	p.DirectWatching = func() bool { return true }
	if watching() {
		t.Fatal("a machine-list or direct viewer alone is not watching the target")
	}
	p.richRowAcked("s/machine/target", 3, 1)
	p.richRowAcked("s/machine/target", 2, 0)
	if !watching() {
		t.Fatal("an older receipt cannot displace a target subscriber")
	}
	p.richRowAcked("s/machine/target", 4, 0)
	now = now.Add(maxAge + time.Second)
	if !watching() {
		t.Fatal("an expired receipt cannot establish target absence")
	}
	p.richRowAcked("s/machine/target", 5, 0)
	p.forgetAudience()
	if !watching() {
		t.Fatal("a new connection needs its own audience receipt")
	}
}

func TestMayHaveSessionViewerProtectsCloudTerminalWatch(t *testing.T) {
	now := time.Now()
	p := &Publisher{MachineID: "machine", Now: func() time.Time { return now }}
	p.richRowAcked("s/machine/target", 1, 0)
	l := &Link{
		opts: LinkOptions{Now: p.Now}, publisher: p, state: adaptercloud.StateConnected,
		settings: cloudport.Settings{Enabled: true},
		identity: adaptercloud.Identity{AccountID: "account", MachineID: "machine", MachineCredential: "fixture"},
		terminals: terminalManager{connections: map[string]*terminalConnection{
			"watch": {terminalID: "other", expires: now.Add(time.Minute)},
		}},
	}
	if l.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("another terminal's watch kept the target open")
	}
	l.terminals.connections["watch"].terminalID = "target"
	if !l.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("a terminal watch must hold its Session even with no rich subscribers")
	}
	l.terminals.connections["watch"].expires = now
	if l.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("an expired watch kept the target open")
	}
	l.state = adaptercloud.StateReconnecting
	if !l.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("a disconnected relay cannot establish target absence")
	}
}

func TestMayHaveSessionViewerReadsLiveTransportState(t *testing.T) {
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &wireBenchRelay{signer: signer}
	r.server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.server.Close)
	spool, err := adaptercloud.NewSpool(adaptercloud.DefaultSpoolLimits(), nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p := &Publisher{MachineID: "mac-01", Now: func() time.Time { return now }}
	p.richRowAcked("s/mac-01/pane-target", 1, 0)
	tr, err := adaptercloud.New(adaptercloud.Options{
		RelayURL:   "ws" + strings.TrimPrefix(r.server.URL, "http") + "/v1/connect",
		NetDial:    r.dial,
		Token:      &adaptercloud.TokenSource{Client: adaptercloud.NewAccountClient(r.server.URL), Credential: "credential"},
		Identity:   adaptercloud.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
		Signer:     signer,
		Spool:      spool,
		Replay:     domaincloud.NewReplayWindow(0),
		ContentKey: key,
		Jitter:     func() float64 { return 0.5 },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = tr.Run(ctx) }()
	t.Cleanup(func() { cancel(); tr.Stop(); <-done })
	select {
	case <-tr.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("transport did not reach connected state")
	}
	// Production Links leave l.state at StateIdle while l.transport tracks
	// live connectivity.
	l := &Link{
		opts:      LinkOptions{Now: p.Now},
		publisher: p,
		transport: tr,
		state:     adaptercloud.StateIdle,
		settings:  cloudport.Settings{Enabled: true},
		identity:  adaptercloud.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
	}
	if l.MayHaveSessionViewer("pane-target", 2*time.Minute) {
		t.Fatal("connected transport with fresh fanout=0 rich receipt was treated as having a viewer")
	}
	cancel()
	tr.Stop()
	<-done
	if !l.MayHaveSessionViewer("pane-target", 2*time.Minute) {
		t.Fatal("stopped transport must fail closed as viewer unknown")
	}
}

func TestProbeSessionViewerRefreshesExpiredReceipt(t *testing.T) {
	for _, tc := range []struct {
		name         string
		probeFanout  int
		wantWatching bool
	}{
		{name: "no subscriber on target allows close after probe", probeFanout: 0, wantWatching: false},
		{name: "active subscriber on target blocks close after probe", probeFanout: 1, wantWatching: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			now := time.Unix(1_700_000_000, 0)
			clock := func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return now
			}
			var seq atomic.Uint64
			var richPublishes atomic.Int32
			p := &Publisher{
				MachineID:      "mac-01",
				Every:          time.Hour,
				Now:            clock,
				Router:         &fixedRouter{body: `{"tasks":[]}`},
				DirectWatching: func() bool { return true },
				Sessions: func(context.Context) ([]byte, bool) {
					return []byte(`{"at":1700000000,"scan":{"complete":true},"sessions":[{"id":"pane-target","state":"idle","assistant":"codex","backend":"tmux"}]}`), true
				},
			}
			p.Publish = func(_ context.Context, o Outbound) error {
				if mirroredStatusChannel(o.Channel) {
					richPublishes.Add(1)
					s := seq.Add(1)
					fanout := tc.probeFanout
					if s == 1 {
						fanout = 0
					}
					go p.richRowAcked(o.Channel, s, fanout)
				}
				return nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); _ = p.Run(ctx) }()
			t.Cleanup(func() { cancel(); <-done })
			// Wait for initial restatePass receipt.
			deadline := time.Now().Add(3 * time.Second)
			for p.mayHaveSessionViewer("pane-target", 2*time.Minute) {
				if time.Now().After(deadline) {
					t.Fatal("initial rich receipt never arrived")
				}
				time.Sleep(5 * time.Millisecond)
			}
			l := &Link{
				opts:      LinkOptions{Now: clock},
				publisher: p,
				state:     adaptercloud.StateConnected,
				settings:  cloudport.Settings{Enabled: true},
				identity:  adaptercloud.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
			}
			// Fresh receipt must not trigger an extra probe publication.
			beforeFresh := richPublishes.Load()
			l.ProbeSessionViewer(ctx, "pane-target", 2*time.Minute)
			if richPublishes.Load() != beforeFresh {
				t.Fatalf("fresh receipt triggered unexpected probe: before=%d after=%d", beforeFresh, richPublishes.Load())
			}
			// Advance past maxAge (2m) but before Heartbeat (4m).
			mu.Lock()
			now = now.Add(2*time.Minute + 15*time.Second)
			mu.Unlock()
			if !l.MayHaveSessionViewer("pane-target", 2*time.Minute) {
				t.Fatal("expired receipt with direct viewer should block before probing")
			}
			l.ProbeSessionViewer(ctx, "pane-target", 2*time.Minute)
			if got := l.MayHaveSessionViewer("pane-target", 2*time.Minute); got != tc.wantWatching {
				t.Fatalf("MayHaveSessionViewer after probe = %v, want %v", got, tc.wantWatching)
			}
			if richPublishes.Load() <= beforeFresh {
				t.Fatal("expected probe to publish one fresh rich row")
			}
		})
	}
}
