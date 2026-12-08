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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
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

func (h *baselineOwnedTerminals) List(context.Context) ([]terminal.Terminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return []terminal.Terminal{{ID: h.id, Status: terminal.Running, Cols: h.frame.Cols, Rows: h.frame.Rows}}, nil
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
	onRetire chan string
}

func (h baselineTerminalHost) TerminalAuthority(string, bool) (cloudport.TerminalVerdict, string) {
	return cloudport.TerminalAllowed, ""
}
func (h baselineTerminalHost) TerminalViewerAccess(string) error { return nil }
func (h baselineTerminalHost) TerminalConnection(_ context.Context, action, _, connection string, _ time.Time) error {
	if action == "retire" && h.onRetire != nil {
		select {
		case h.onRetire <- connection:
		default:
		}
	}
	return nil
}

func baselineExpectedWireFrame(frame terminal.Frame) any {
	lines := frame.Lines
	if lines == nil {
		lines = []string{}
	}
	mouse := contract.TerminalMouseMode(frame.Modes.Mouse)
	if mouse == "" {
		mouse = contract.TerminalMouseMode(terminal.MouseNone)
	}
	wire := contract.TerminalFrame{
		Rev: frame.Rev, At: float64(frame.At.UnixMilli()) / 1000,
		Cols: int64(frame.Cols), Rows: int64(frame.Rows), Lines: lines, Dead: frame.Dead,
		Cursor: contract.TerminalCursor{X: int64(frame.Cursor.X), Y: int64(frame.Cursor.Y),
			Visible: frame.Cursor.Visible, Shape: contract.TerminalCursorShape(frame.Cursor.Shape), Blinking: frame.Cursor.Blinking},
		Modes: contract.TerminalModes{AppCursor: frame.Modes.AppCursor, AppKeypad: frame.Modes.AppKeypad,
			Mouse: mouse, MouseSgr: frame.Modes.MouseSGR, Alt: frame.Modes.Alt},
	}
	raw, _ := json.Marshal(wire)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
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

	var clockMu sync.Mutex
	var clockShift time.Duration
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return time.Now().Add(clockShift)
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		clockShift += d
		clockMu.Unlock()
	}

	spool, err := adaptercloud.NewSpool(adaptercloud.DefaultSpoolLimits(), nil, nowFn)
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
		identity: cloudport.Identity{MachineID: "machine"},
		opts:     LinkOptions{Now: nowFn, TerminalService: func() (*terminals.Service, error) { return svc, nil }},
		settings: cloudport.Settings{TerminalDirect: mode != "relay"},
	}
	l.gen.relay = &Relay{Transport: wrapTestTransport(&adaptercloud.Transport{}), Spool: wrapTestSpool(spool), MachineID: "machine", Signer: signer, Secret: master, KeyID: domaincloud.MasterKeyID}
	retired := make(chan string, 8)
	bh := baselineTerminalHost{TerminalHost: l.TerminalHost(), onRetire: retired}
	termSvc := cloudterminal.NewLoopback(bh, nil)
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
	l.gen.transport = wrapTestTransport(tr)

	ctx, cancel := context.WithCancel(context.Background())
	waitTerm := termSvc.Start(ctx)
	var peer *fixtureBrowserPeer
	var observedRetired bool
	t.Cleanup(func() {
		if !observedRetired {
			termSvc.OnDisconnect()
			select {
			case <-retired:
				observedRetired = true
			case <-time.After(3 * time.Second):
				t.Error("retirement worker did not complete")
			}
		}
		cancel()
		waitTerm()
		if peer != nil {
			if err := peer.pc.GracefulClose(); err != nil {
				t.Error(err)
			}
		}
		termSvc.CloseMux()
		t.Log("CLEANUP peers_gracefully_joined=true retirement_observed=true")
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
			if row, ok := spool.Row(seq); ok && len(row.Sealed) > 0 {
				return row
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for spool row %d", seq)
			}
			time.Sleep(time.Millisecond)
		}
	}

	var receiver *adaptercloud.Conn
	var relay *wireBenchRelay
	activeConn := testConnection
	var directSpoolGuardSeq uint64
	var relayPubBefore, relayAcksBefore int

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
		if err := json.Unmarshal(plain, &ans); err != nil {
			t.Fatal(err)
		}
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
		_ = peer.next(t) // initial direct frame (frame_seq=1)
		ack0, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: 1})
		if err := peer.dc.SendText(string(ack0)); err != nil {
			t.Fatal(err)
		}
		// Activate the direct connection so the old connection retires before active measurements.
		deliverReq("activate_connection", "c6000001-0000-4000-8000-000000000025", activeConn, map[string]any{"old_connection": testConnection, "first_frame_seq": 1})
		row5 := waitRow(5)
		termSvc.ReceiptSettled(row5.Recipient, row5.Seq, cloudport.SettleDelivered)
		select {
		case <-retired:
		case <-time.After(3 * time.Second):
			t.Fatal("old connection did not retire after activate_connection")
		}
		directSpoolGuardSeq = 6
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
			t.Log("CLEANUP relay_handlers_joined=true receiver_closed=true")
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
		l.gen.relay.Transport = wrapTestTransport(rtr)
		rctx, rcancel := context.WithCancel(context.Background())
		rdone := make(chan struct{})
		go func() { defer close(rdone); _ = rtr.Run(rctx) }()
		t.Cleanup(func() {
			rcancel()
			rtr.Stop()
			<-rdone
			t.Log("CLEANUP transport_run_joined=true")
		})
		select {
		case <-rtr.Ready():
		case <-time.After(5 * time.Second):
			t.Fatal("local relay handshake timeout")
		}
		deliverReq("open_connection", testRequestID, testConnection, nil)
		if _, err := receiver.Read(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("open_connection receipt read failed: %v", err)
		}
		deliverReq("read", "c6000001-0000-4000-8000-000000000024", testConnection, nil)
		if _, err := receiver.Read(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("read receipt read failed: %v", err)
		}
		if _, err := receiver.Read(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("initial relay frame read failed: %v", err)
		}
		terminalBaselineWait(t, func() bool {
			relay.mu.Lock()
			defer relay.mu.Unlock()
			return len(relay.published) == 3 && relay.acks == 3
		})
		relay.mu.Lock()
		relayPubBefore, relayAcksBefore = len(relay.published), relay.acks
		relay.mu.Unlock()
	}

	u, s := wireBenchCPUParts(t)
	t.Logf("BASELINE carrier=%s phase=init wall_ns=%d combined_user_ns=%d combined_system_ns=%d", mode, time.Since(initAt).Nanoseconds(), u-iu, s-is)

	idleAt := time.Now()
	u, s = wireBenchCPUParts(t)
	time.Sleep(100 * time.Millisecond)
	u1, s1 := wireBenchCPUParts(t)
	t.Logf("BASELINE carrier=%s phase=idle wall_ns=%d combined_user_ns=%d combined_system_ns=%d", mode, time.Since(idleAt).Nanoseconds(), u1-u, s1-s)

	var envelopeBytes, plainBytes, directMessageBytes, directAckBytes int
	var latencies []int64
	var lastEnvelopeSeq uint64
	activity := time.Now()
	u, s = wireBenchCPUParts(t)
	for i := 1; i <= 8; i++ {
		frame.Rev = fmt.Sprint(i)
		start := time.Now()
		hostTerms.push(frame)
		var raw []byte
		if peer != nil {
			var message []byte
			select {
			case message = <-peer.msgs:
			case <-time.After(5 * time.Second):
				t.Fatal("no direct frame")
			}
			var m fixtureDirectMessage
			if err := json.Unmarshal(message, &m); err != nil {
				t.Fatal(err)
			}
			if m.T != "env" {
				t.Fatalf("unexpected direct message %s", m.T)
			}
			raw = m.E
			directMessageBytes += len(message)
		} else {
			b, err := receiver.Read(time.Now().Add(5 * time.Second))
			if err != nil {
				t.Fatal(err)
			}
			var wrapper adaptercloud.EnvelopeFrame
			if err := json.Unmarshal(b, &wrapper); err != nil || wrapper.Type != "envelope" {
				t.Fatalf("relay wrapper: %v %s", err, b)
			}
			raw = wrapper.Envelope
		}
		env, err := domaincloud.DecodeEnvelope(raw)
		if err != nil {
			t.Fatal(err)
		}
		if env.Ch != "term/machine/viewer/"+activeConn || env.Sender != "machine" || env.KeyID != testKeyID || (i > 1 && env.Seq != lastEnvelopeSeq+1) {
			t.Fatalf("wrong envelope channel or sequence: %s %d", env.Ch, env.Seq)
		}
		lastEnvelopeSeq = env.Seq
		plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true })
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Type       string          `json:"type"`
			Connection string          `json:"connection"`
			TerminalID string          `json:"terminal_id"`
			FrameSeq   uint64          `json:"frame_seq"`
			Frame      json.RawMessage `json:"frame"`
		}
		if err := json.Unmarshal(plain, &got); err != nil {
			t.Fatal(err)
		}
		var actual any
		if err := json.Unmarshal(got.Frame, &actual); err != nil {
			t.Fatal(err)
		}
		want := baselineExpectedWireFrame(frame)
		if got.Type != "terminal_frame" || got.Connection != activeConn || got.TerminalID != string(termID) || got.FrameSeq != uint64(i+1) || !reflect.DeepEqual(want, actual) {
			t.Fatalf("wrong full frame: %s", plain)
		}
		if peer != nil {
			if _, ok := spool.Row(directSpoolGuardSeq + uint64(i-1)); ok {
				t.Fatal("direct frame leaked onto relay spool")
			}
			ack, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: uint64(i + 1)})
			directAckBytes += len(ack)
			if err := peer.dc.SendText(string(ack)); err != nil {
				t.Fatal(err)
			}
		} else {
			wantAcks := relayAcksBefore + i
			terminalBaselineWait(t, func() bool {
				relay.mu.Lock()
				defer relay.mu.Unlock()
				return relay.acks >= wantAcks
			})
		}
		latencies = append(latencies, time.Since(start).Nanoseconds())
		plainBytes += len(plain)
		envelopeBytes += len(raw)
	}
	u1, s1 = wireBenchCPUParts(t)
	t.Logf("BASELINE carrier=%s phase=active frames=8 viewers=1 wall_ns=%d combined_user_ns=%d combined_system_ns=%d plaintext_bytes=%d envelope_bytes=%d direct_message_json_bytes=%d direct_ack_json_bytes=%d latency_ns=%v",
		mode, time.Since(activity).Nanoseconds(), u1-u, s1-s, plainBytes, envelopeBytes, directMessageBytes, directAckBytes, latencies)

	if relay != nil {
		relay.mu.Lock()
		pubDelta := len(relay.published) - relayPubBefore
		ackDelta := relay.acks - relayAcksBefore
		t.Logf("WIRE carrier=relay publish_ws_bytes=%d viewer_ws_bytes=%d relay_ack_ws_bytes=%d http_upgrade_bytes=%d publishes=%d acks=%d retries=%d",
			relay.frameBytes, relay.viewerBytes, relay.ackBytes, relay.handshakeBytes, pubDelta, ackDelta, relay.retries)
		if pubDelta != 8 || ackDelta != 8 || relay.retries != 0 {
			t.Errorf("relay count mismatch: publishes=%d acks=%d retries=%d", pubDelta, ackDelta, relay.retries)
		}
		relay.mu.Unlock()
		_ = receiver.Close()
	} else {
		select {
		case m := <-peer.msgs:
			t.Fatalf("unexpected duplicate message %s", m)
		case <-time.After(20 * time.Millisecond):
		}
	}

	if mode == "direct" {
		failureAt := time.Now()
		fu, fs := wireBenchCPUParts(t)
		// Send frame 10 and answer with a wrong ACK; the next frame stays deferred.
		frame.Rev = "9"
		hostTerms.push(frame)
		m := peer.next(t)
		env, err := domaincloud.DecodeEnvelope(m.E)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true }); err != nil {
			t.Fatal(err)
		}
		wrongAck, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: 999})
		if err := peer.dc.SendText(string(wrongAck)); err != nil {
			t.Fatal(err)
		}
		frame.Rev = "10"
		hostTerms.push(frame)
		select {
		case extra := <-peer.msgs:
			t.Fatalf("wrong ACK released pending frame: %s", extra)
		case <-time.After(50 * time.Millisecond):
		}
		// Advance clock past direct ACK timeout and let the sweep retire the connection.
		advanceClock((cloudterminal.CloudTerminalDirectAckSecondsLimit + 1) * time.Second)
		select {
		case connID := <-retired:
			if connID != activeConn {
				t.Fatalf("retired connection = %q, want %q", connID, activeConn)
			}
			observedRetired = true
		case <-time.After((cloudterminal.CloudTerminalSweepSecondsLimit + 3) * time.Second):
			t.Fatal("late ACK did not retire connection")
		}
		if r := termSvc.Capacity(capacity.CloudTerminalConnections); r.Used != 0 {
			t.Fatalf("retired connection still occupied slot: %+v", r)
		}
		lateAck, _ := json.Marshal(fixtureDirectMessage{T: "ack", Connection: activeConn, FrameSeq: 10})
		_ = peer.dc.SendText(string(lateAck))
		frame.Rev = "11"
		hostTerms.push(frame)
		select {
		case extra := <-peer.msgs:
			t.Fatalf("retired connection accepted frame: %s", extra)
		case <-time.After(50 * time.Millisecond):
		}
		t.Log("FAILURE wrong_ack=deferred late_ack=retired retired_send=canceled recovery=separate_new_connection_subtest; no browser fallback claim")
		fu1, fs1 := wireBenchCPUParts(t)
		t.Logf("BASELINE carrier=direct phase=controlled_failure wall_ns=%d combined_user_ns=%d combined_system_ns=%d", time.Since(failureAt).Nanoseconds(), fu1-fu, fs1-fs)
	}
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
