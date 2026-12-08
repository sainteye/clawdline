package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

type baselineOwnedTerminals struct {
	ports.OwnedTerminals
	mu      sync.Mutex
	id      terminal.ID
	frame   terminal.Frame
	changed chan struct{}
}

func (h *baselineOwnedTerminals) Frame(context.Context, terminal.ID) (terminal.Frame, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.frame, nil
}
func (h *baselineOwnedTerminals) Changed(context.Context, terminal.ID) (<-chan struct{}, func(), error) {
	return h.changed, func() {}, nil
}
func (h *baselineOwnedTerminals) push(f terminal.Frame) {
	h.mu.Lock()
	h.frame = f
	h.mu.Unlock()
	select {
	case h.changed <- struct{}{}:
	default:
	}
}

type baselineTerminalHost struct {
	cloudport.TerminalHost
	term    *cloudterminal.Service
	spool   *adaptercloud.Spool
	onRetir chan string
}

func (h baselineTerminalHost) TerminalAuthority(string, bool) (cloudport.TerminalVerdict, string) {
	return cloudport.TerminalAllowed, ""
}
func (h baselineTerminalHost) TerminalViewerAccess(string) error { return nil }
func (h baselineTerminalHost) TerminalConnection(_ context.Context, action, _, connection string, _ time.Time) error {
	if action == "retire" && h.onRetir != nil {
		select {
		case h.onRetir <- connection:
		default:
		}
	}
	return nil
}

// This is a carrier comparison, not an optimization claim. All peers, relay,
// crypto and publisher share one Go process; CPU cannot be attributed to a
// publisher alone. fixtureBrowserPeer is a loopback Pion peer, never a real browser.
func TestTerminalCarrierBaseline(t *testing.T) {
	if os.Getenv("CLAWDLINE_TERMINAL_BASELINE") != "1" {
		t.Skip("opt-in local baseline")
	}
	wireBenchCPUParts(t)
	for _, mode := range []string{"direct", "relay", "direct_recovery"} {
		t.Run(mode, func(t *testing.T) { terminalCarrierBaseline(t, mode) })
	}
}

func terminalCarrierBaseline(t *testing.T, mode string) {
	t.Helper()
	initAt := time.Now()
	iu, is := wireBenchCPUParts(t)

	spool, err := adaptercloud.NewSpool(adaptercloud.DefaultSpoolLimits(), nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	master, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	termID := terminal.NewID()
	frame := terminal.Frame{Rev: "0", At: time.Unix(1700000000, 0), Cols: 80, Rows: 24}
	for row := 0; row < 24; row++ {
		frame.Lines = append(frame.Lines, fmt.Sprintf("%02d %s", row, strings.Repeat("synthetic ", 7)))
	}
	hostTerms := &baselineOwnedTerminals{id: termID, frame: frame, changed: make(chan struct{}, 1)}
	svc := terminals.New(hostTerms, func(terminals.Principal) error { return nil })

	l := &Link{
		identity: adaptercloud.Identity{MachineID: "machine"},
		opts:     LinkOptions{Now: time.Now, TerminalService: func() (*terminals.Service, error) { return svc, nil }},
		settings: cloudport.Settings{TerminalDirect: mode != "relay"},
	}
	l.relay = &Relay{Transport: &adaptercloud.Transport{}, Spool: spool, MachineID: "machine", Signer: signer, Secret: master, KeyID: domaincloud.MasterKeyID}
	retired := make(chan string, 8)
	var termSvc *cloudterminal.Service
	bh := baselineTerminalHost{TerminalHost: l.TerminalHost(), spool: spool, onRetir: retired}
	termSvc = cloudterminal.NewLoopback(bh, nil)
	bh.term = termSvc
	l.SetTerminalIngress(termSvc)

	tr, err := adaptercloud.New(adaptercloud.Options{
		RelayURL: "wss://relay.invalid", Token: &adaptercloud.TokenSource{},
		Identity: adaptercloud.Identity{AccountID: "account", MachineID: "machine", MachineCredential: "credential"},
		Signer:   signer, Replay: domaincloud.NewReplayWindow(64), ContentKey: master,
		PublicKeyFor: func(sender string) (ed25519.PublicKey, bool) { return viewer.PublicKey(), sender == "viewer" },
	})
	if err != nil {
		t.Fatal(err)
	}
	l.transport = tr

	ctx, cancel := context.WithCancel(context.Background())
	waitTerm := termSvc.Start(ctx)
	t.Cleanup(func() {
		cancel()
		waitTerm()
		termSvc.CloseMux()
	})

	deliverReq := func(op, reqID, conn string, body any) {
		m := map[string]any{"v": 1, "type": "terminal_request", "request_id": reqID, "connection": conn, "operation": op}
		if op == "open_connection" || op == "rekey_connection" {
			m["key_id"] = testKeyID
			m["key"] = base64.StdEncoding.EncodeToString(key.Bytes())
		}
		if op == "read" {
			m["terminal_id"] = string(termID)
			m["client"] = "tab"
		}
		if body != nil {
			m["body"] = body
		}
		raw, _ := json.Marshal(m)
		termSvc.Deliver(cloudport.TerminalInbound{
			Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
			Sender: "viewer", VerifiedKey: viewer.PublicKey(), Plaintext: raw,
		})
	}
	waitRow := func(seq uint64) adaptercloud.SpoolRow {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if row, ok := spool.Row(seq); ok {
				return row
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for spool row %d", seq)
			}
			time.Sleep(time.Millisecond)
		}
	}

	var peer *fixtureBrowserPeer
	var receiver *adaptercloud.Conn
	var relay *wireBenchRelay
	activeConn := testConnection

	if mode != "relay" {
		deliverReq("open_connection", testRequestID, testConnection, nil)
		row0 := waitRow(0)
		termSvc.ReceiptSettled(row0.Recipient, row0.Seq, cloudport.SettleDelivered)

		var offer string
		peer, offer = newFixtureBrowserPeer(t)
		deliverReq("direct_offer", "c6000001-0000-4000-8000-000000000021", testConnection, sealFixtureDirectOffer(t, key, testConnection, offer))
		row1 := waitRow(1)
		env, err := domaincloud.DecodeEnvelope(row1.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true })
		if err != nil {
			t.Fatal(err)
		}
		var ans struct {
			Result struct {
				SDP string `json:"sdp"`
			} `json:"result"`
		}
		_ = json.Unmarshal(plain, &ans)
		if err := peer.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans.Result.SDP}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-peer.opened:
		case <-time.After(5 * time.Second):
			t.Fatal("direct peer did not open")
		}
		terminalBaselineWait(t, termSvc.DirectWatching)

		deliverReq("read", "c6000001-0000-4000-8000-000000000022", testConnection, nil)
		row2 := waitRow(2)
		termSvc.ReceiptSettled(row2.Recipient, row2.Seq, cloudport.SettleDelivered)
		row3 := waitRow(3)
		termSvc.ReceiptSettled(row3.Recipient, row3.Seq, cloudport.SettleDelivered)

		activeConn = "AQEBAQEBAQEBAQEBAQEBAQ"
		deliverReq("rekey_connection", "c6000001-0000-4000-8000-000000000023", activeConn, map[string]any{"old_connection": testConnection, "carrier": "direct"})
		row4 := waitRow(4)
		termSvc.ReceiptSettled(row4.Recipient, row4.Seq, cloudport.SettleDelivered)
		_ = peer.next(t) // initial frame
		ack0, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: 1})
		_ = peer.dc.SendText(string(ack0))
	} else {
		relay = &wireBenchRelay{signer: signer}
		var handlers sync.WaitGroup
		relay.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.Add(1)
			defer handlers.Done()
			relay.serve(w, r)
		}))
		t.Cleanup(func() {
			if receiver != nil {
				_ = receiver.Close()
			}
			relay.server.Close()
			relay.mu.Lock()
			viewers := append([]*wireBenchPeer(nil), relay.viewers...)
			machine := relay.machine
			relay.mu.Unlock()
			for _, v := range viewers {
				_ = v.c.Close()
			}
			if machine != nil {
				_ = machine.c.Close()
			}
			handlers.Wait()
		})
		url := "ws" + strings.TrimPrefix(relay.server.URL, "http") + "/v1/connect"
		receiver, err = adaptercloud.Dial(url+"?role=viewer", adaptercloud.DialOptions{NetDial: relay.dial})
		if err != nil {
			t.Fatal(err)
		}
		terminalBaselineWait(t, func() bool { relay.mu.Lock(); defer relay.mu.Unlock(); return len(relay.viewers) == 1 })
		rtr, err := adaptercloud.New(adaptercloud.Options{
			RelayURL: url, NetDial: relay.dial,
			Token:    &adaptercloud.TokenSource{Client: adaptercloud.NewAccountClient(relay.server.URL), Credential: "credential"},
			Identity: adaptercloud.Identity{AccountID: "usr_test", MachineID: "mac-01", MachineCredential: "credential"},
			Signer:   signer, Spool: spool, Replay: domaincloud.NewReplayWindow(0), ContentKey: master,
			Jitter: func() float64 { return 0.5 },
			OnSettled: func(ch string, seq uint64, kind adaptercloud.SettleKind) {
				termSvc.ReceiptSettled(ch, seq, cloudport.SettleKind(kind))
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		l.relay.Transport = rtr
		rctx, rcancel := context.WithCancel(context.Background())
		rdone := make(chan struct{})
		go func() { defer close(rdone); _ = rtr.Run(rctx) }()
		t.Cleanup(func() { rcancel(); rtr.Stop(); <-rdone })
		select {
		case <-rtr.Ready():
		case <-time.After(5 * time.Second):
			t.Fatal("local relay handshake timeout")
		}
		deliverReq("open_connection", testRequestID, testConnection, nil)
		_, _ = receiver.Read(time.Now().Add(5 * time.Second))
		deliverReq("read", "c6000001-0000-4000-8000-000000000024", testConnection, nil)
		_, _ = receiver.Read(time.Now().Add(5 * time.Second))
		_, _ = receiver.Read(time.Now().Add(5 * time.Second))
	}

	u, s := wireBenchCPUParts(t)
	t.Logf("BASELINE carrier=%s phase=init wall_ns=%d combined_user_ns=%d combined_system_ns=%d", mode, time.Since(initAt).Nanoseconds(), u-iu, s-is)

	activity := time.Now()
	u, s = wireBenchCPUParts(t)
	var envelopeBytes, plainBytes int
	for i := 1; i <= 8; i++ {
		frame.Rev = fmt.Sprint(i)
		hostTerms.push(frame)
		var raw []byte
		if peer != nil {
			m := peer.next(t)
			raw = m.E
			ack, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: uint64(i + 1)})
			_ = peer.dc.SendText(string(ack))
		} else {
			b, err := receiver.Read(time.Now().Add(5 * time.Second))
			if err != nil {
				t.Fatal(err)
			}
			var wrapper adaptercloud.EnvelopeFrame
			if err := json.Unmarshal(b, &wrapper); err != nil {
				t.Fatal(err)
			}
			raw = wrapper.Envelope
		}
		env, err := domaincloud.DecodeEnvelope(raw)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true })
		if err != nil {
			t.Fatal(err)
		}
		plainBytes += len(plain)
		envelopeBytes += len(raw)
	}
	u1, s1 := wireBenchCPUParts(t)
	t.Logf("BASELINE carrier=%s phase=active frames=8 viewers=1 wall_ns=%d combined_user_ns=%d combined_system_ns=%d plaintext_bytes=%d envelope_bytes=%d",
		mode, time.Since(activity).Nanoseconds(), u1-u, s1-s, plainBytes, envelopeBytes)
}

func terminalBaselineWait(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("terminal baseline acknowledgement/registration timeout")
		}
		time.Sleep(time.Millisecond)
	}
}
