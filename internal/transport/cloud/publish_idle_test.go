package cloud

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/publish"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

type stubWatchTerminalIngress struct {
	cloudport.TerminalIngress
	watching string
}

func (s *stubWatchTerminalIngress) WatchesTerminal(id string) bool { return s.watching == id }

func bindPublisherHost(l *Link, p *publish.Publisher) {
	host := l.PublishHost()
	p.ConnectionState = host.ConnectionState
	p.WatchesTerminal = host.WatchesTerminal
	p.ProbeAckTimeout = cloudterminal.CloudTerminalDirectAckSecondsLimit * time.Second
	l.SetPublishIngress(p)
}

func TestMayHaveSessionViewerProtectsCloudTerminalWatch(t *testing.T) {
	now := time.Now()
	p := &publish.Publisher{Descriptor: publish.Descriptor{MachineID: "machine"}, Now: func() time.Time { return now }}
	p.RichRowAcked("s/machine/target", 1, 0)
	watch := &stubWatchTerminalIngress{watching: "other"}
	l := &Link{
		opts: LinkOptions{Now: p.Now}, lifecycle: linkLifecycle{state: adaptercloud.StateConnected},
		settings: cloudport.Settings{Enabled: true},
		identity: cloudport.Identity{AccountID: "account", MachineID: "machine", MachineCredential: "fixture"},
	}
	l.SetTerminalIngress(watch)
	bindPublisherHost(l, p)
	if p.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("another terminal's watch kept the target open")
	}
	watch.watching = "target"
	if !p.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("a terminal watch must hold its Session even with no rich subscribers")
	}
	watch.watching = ""
	if p.MayHaveSessionViewer("target", time.Minute) {
		t.Fatal("an expired watch kept the target open")
	}
	l.lifecycle.state = adaptercloud.StateReconnecting
	if !p.MayHaveSessionViewer("target", time.Minute) {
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
	p := &publish.Publisher{Descriptor: publish.Descriptor{MachineID: "mac-01"}, Now: func() time.Time { return now }}
	p.RichRowAcked("s/mac-01/pane-target", 1, 0)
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
	l := &Link{
		opts:      LinkOptions{Now: p.Now},
		gen:       linkGeneration{transport: wrapTestTransport(tr)},
		lifecycle: linkLifecycle{state: adaptercloud.StateIdle},
		settings:  cloudport.Settings{Enabled: true},
		identity:  cloudport.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
	}
	bindPublisherHost(l, p)
	if p.MayHaveSessionViewer("pane-target", 2*time.Minute) {
		t.Fatal("connected transport with fresh fanout=0 rich receipt was treated as having a viewer")
	}
	cancel()
	tr.Stop()
	<-done
	if !p.MayHaveSessionViewer("pane-target", 2*time.Minute) {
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
			p := &publish.Publisher{
				Descriptor:     publish.Descriptor{MachineID: "mac-01"},
				Every:          time.Hour,
				Now:            clock,
				Router:         &fixedRouter{body: `{"tasks":[]}`},
				DirectWatching: func() bool { return true },
				Sessions: func(context.Context) ([]byte, bool) {
					return []byte(`{"at":1700000000,"scan":{"complete":true},"sessions":[{"id":"pane-target","state":"idle","assistant":"codex","backend":"tmux"}]}`), true
				},
			}
			p.Publish = func(_ context.Context, o cloudport.SnapshotFrame) error {
				if mirroredStatusChannel(o.Channel) {
					richPublishes.Add(1)
					s := seq.Add(1)
					fanout := tc.probeFanout
					if s == 1 {
						fanout = 0
					}
					go p.RichRowAcked(o.Channel, s, fanout)
				}
				return nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); _ = p.Run(ctx) }()
			t.Cleanup(func() { cancel(); <-done })
			deadline := time.Now().Add(3 * time.Second)
			for p.MayHaveSessionViewer("pane-target", 2*time.Minute) {
				if time.Now().After(deadline) {
					t.Fatal("initial rich receipt never arrived")
				}
				time.Sleep(5 * time.Millisecond)
			}
			l := &Link{
				opts:      LinkOptions{Now: clock},
				lifecycle: linkLifecycle{state: adaptercloud.StateConnected},
				settings:  cloudport.Settings{Enabled: true},
				identity:  cloudport.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
			}
			bindPublisherHost(l, p)
			beforeFresh := richPublishes.Load()
			p.ProbeSessionViewer(ctx, "pane-target", 2*time.Minute)
			if richPublishes.Load() != beforeFresh {
				t.Fatalf("fresh receipt triggered unexpected probe: before=%d after=%d", beforeFresh, richPublishes.Load())
			}
			mu.Lock()
			now = now.Add(2*time.Minute + 15*time.Second)
			mu.Unlock()
			if !p.MayHaveSessionViewer("pane-target", 2*time.Minute) {
				t.Fatal("expired receipt with direct viewer should block before probing")
			}
			p.ProbeSessionViewer(ctx, "pane-target", 2*time.Minute)
			if got := p.MayHaveSessionViewer("pane-target", 2*time.Minute); got != tc.wantWatching {
				t.Fatalf("MayHaveSessionViewer after probe = %v, want %v", got, tc.wantWatching)
			}
			if richPublishes.Load() <= beforeFresh {
				t.Fatal("expected probe to publish one fresh rich row")
			}
		})
	}
}
