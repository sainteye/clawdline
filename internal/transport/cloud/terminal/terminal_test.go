package terminal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type blockingCloudListHost struct {
	ports.OwnedTerminals
	entered chan struct{}
	release chan struct{}
}

func (h *blockingCloudListHost) List(ctx context.Context) ([]terminal.Terminal, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	select {
	case <-h.release:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSlowCloudListDoesNotBlockInputAdmission(t *testing.T) {
	h := newFakeTerminalHost(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host := &blockingCloudListHost{entered: make(chan struct{}, 1), release: make(chan struct{})}
	svc := terminals.New(host, func(terminals.Principal) error { return nil })
	h.terminalSvcFn = func() (*terminals.Service, error) { return svc, nil }
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: key,
		expires: time.Now().Add(time.Minute), receipts: receiptWindow{items: map[string][]byte{}}}
	s := New(h)
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	request := func(operation, id string) cloudport.TerminalInbound {
		data, err := json.Marshal(terminalRequest{V: 1, Type: "terminal_request", RequestID: id,
			Connection: testConnection, Operation: operation, TerminalID: "invalid"})
		if err != nil {
			t.Fatal(err)
		}
		return cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl), Sender: "viewer", Plaintext: data}
	}
	ctx, cancel := context.WithCancel(context.Background())
	wait := s.Start(ctx)
	defer func() { close(host.release); cancel(); wait() }()
	s.Deliver(request("list", testRequestID))
	select {
	case <-host.entered:
	case <-time.After(time.Second):
		t.Fatal("list did not reach the blocking host")
	}
	for i := 0; i < CloudTerminalListIngressLimit; i++ {
		s.Deliver(request("list", fmt.Sprintf("12345678-1234-4123-8123-%012x", i+10)))
	}
	busyID := fmt.Sprintf("12345678-1234-4123-8123-%012x", 99)
	s.Deliver(request("list", busyID))
	busyDeadline := time.After(500 * time.Millisecond)
	for s.terminals.receipt(c, busyID) == nil {
		select {
		case <-busyDeadline:
			t.Fatal("full list queue did not return a keyed busy receipt")
		case <-time.After(time.Millisecond):
		}
	}
	var busy terminalReceipt
	if err := json.Unmarshal(s.terminals.receipt(c, busyID), &busy); err != nil || busy.Error != string(terminal.CodeBusy) {
		t.Fatalf("full list queue receipt: %+v, %v", busy, err)
	}
	start := time.Now()
	inputID := fmt.Sprintf("12345678-1234-4123-8123-%012x", 2)
	s.Deliver(request("input", inputID))
	deadline := time.After(500 * time.Millisecond)
	for {
		if raw := s.terminals.receipt(c, inputID); raw != nil {
			var receipt terminalReceipt
			if err := json.Unmarshal(raw, &receipt); err != nil {
				t.Fatal(err)
			}
			if receipt.Operation != "input" || receipt.Status != "refused" || receipt.Error != string(terminal.CodeInvalid) {
				t.Fatalf("unexpected input receipt: %+v", receipt)
			}
			if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
				t.Fatalf("input waited %s behind list", elapsed)
			}
			return
		}
		select {
		case <-deadline:
			t.Fatal("input waited behind blocked list")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestFullCloudListLaneStillAdmitsConnectionRequest(t *testing.T) {
	h := newFakeTerminalHost(t)
	s := New(h)
	s.requests = make(chan cloudport.TerminalInbound, CloudTerminalIngressLimit)
	s.lists = make(chan cloudport.TerminalInbound, CloudTerminalListIngressLimit)
	s.refusals = make(chan cloudport.TerminalInbound, CloudTerminalRefusalsLimit)
	for i := 0; i < CloudTerminalListIngressLimit; i++ {
		s.lists <- cloudport.TerminalInbound{}
	}
	data, err := json.Marshal(terminalRequest{V: 1, Type: "terminal_request", RequestID: testRequestID,
		Connection: testConnection, Operation: "open_connection"})
	if err != nil {
		t.Fatal(err)
	}
	s.Deliver(cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
		Sender: "viewer", Plaintext: data})
	if len(s.requests) != 1 || len(s.refusals) != 0 {
		t.Fatalf("connection admission waited behind full list lane: stateful=%d refusals=%d",
			len(s.requests), len(s.refusals))
	}
}

func TestTerminalFramesWaitForRelaySettlementAndKeepNewestCapture(t *testing.T) {
	h := newFakeTerminalHost(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := terminal.NewID()
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: key,
		expires: time.Now().Add(time.Minute), terminalID: id}
	s := New(h)
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	svc := terminals.New(nil, func(terminals.Principal) error { return nil })
	p := terminals.Principal{Device: "viewer", Cloud: true}
	first := time.Now().Add(-4 * time.Second)
	for index, at := range []time.Time{first, first.Add(time.Second), first.Add(2 * time.Second)} {
		err := s.sendTerminalFrame(context.Background(), svc, p, c, id, terminal.Frame{Rev: "still", At: at, Lines: []string{"$ "}})
		if index == 0 && err != nil || index > 0 && !errors.Is(err, terminals.ErrFrameDeferred) {
			t.Fatalf("frame %d: %v", index, err)
		}
	}
	if _, ok := h.Row(1); ok {
		t.Fatal("a second frame entered the spool before ACK")
	}
	if c.frames.publishedSeq != 1 {
		t.Fatalf("published %d frames before ACK", c.frames.publishedSeq)
	}
	s.ReceiptSettled("term/machine/viewer/"+testConnection, c.frames.pendingSeq, cloudport.SettleDelivered)
	latest := time.Now()
	if err := s.sendTerminalFrame(context.Background(), svc, p, c, id, terminal.Frame{Rev: "still", At: latest, Lines: []string{"$ "}}); err != nil {
		t.Fatal(err)
	}
	row, ok := h.Row(1)
	if !ok {
		t.Fatal("fresh frame was not sent after ACK")
	}
	env, err := domaincloud.DecodeEnvelope(row.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return h.signer.PublicKey(), true })
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		FrameSeq   uint64  `json:"frame_seq"`
		CapturedAt float64 `json:"captured_at"`
		Frame      struct {
			At float64 `json:"at"`
		} `json:"frame"`
	}
	if err := json.Unmarshal(plain, &frame); err != nil {
		t.Fatal(err)
	}
	if frame.FrameSeq != 2 || frame.CapturedAt != float64(latest.UnixMilli())/1000 || frame.Frame.At != frame.CapturedAt {
		t.Fatalf("ACK did not release a freshly signed full frame: %+v", frame)
	}
}

func TestTerminalDeltaUsesOnlyObservedCompleteBase(t *testing.T) {
	l, _, c, svc, _ := terminalLifecycleFixture(t)
	c.frames.deltaV1 = true
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	base := terminal.Frame{Rev: "base", At: time.Now(), Cols: 80, Rows: 3,
		Lines: []string{strings.Repeat("a", 80), strings.Repeat("b", 80), strings.Repeat("c", 80)}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, base); err != nil {
		t.Fatal(err)
	}
	if c.frames.base != nil || c.frames.candidate == nil || c.frames.pendingChannel != "term/machine/viewer/"+c.id {
		t.Fatal("first frame did not remain a pending complete candidate")
	}
	newest := base
	newest.Rev = "newest"
	newest.Lines = append([]string(nil), base.Lines...)
	newest.Lines[1] = strings.Repeat("z", 80)
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, newest); !errors.Is(err, terminals.ErrFrameDeferred) {
		t.Fatalf("first deferred change: %v", err)
	}
	newest.Lines[1] = strings.Repeat("y", 80)
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, newest); !errors.Is(err, terminals.ErrFrameDeferred) {
		t.Fatalf("second deferred change: %v", err)
	}
	l.ReceiptSettled(c.frames.pendingChannel, c.frames.pendingSeq, cloudport.SettleDelivered)
	if c.frames.base == nil || c.frames.base.Rev != "base" {
		t.Fatal("delivered candidate did not become base")
	}
	delta, ok := terminalDeltaPayload(c.terminalID, c, 2, newest)
	if !ok {
		t.Fatal("eligible single-row change did not make a delta")
	}
	var got struct {
		BaseSeq     uint64               `json:"base_seq"`
		BaseRev     string               `json:"base_rev"`
		ChangedRows []terminalChangedRow `json:"changed_rows"`
		ScreenHash  string               `json:"screen_hash"`
	}
	if err := json.Unmarshal(delta, &got); err != nil {
		t.Fatal(err)
	}
	if got.BaseSeq != 1 || got.BaseRev != "base" || len(got.ChangedRows) != 1 || got.ChangedRows[0].Row != 1 || got.ChangedRows[0].Line != newest.Lines[1] {
		t.Fatalf("wrong newest row delta: %+v", got)
	}
	hash, _ := terminalScreenHash(newest.Lines)
	if got.ScreenHash != hash {
		t.Fatal("screen hash mismatch")
	}
	full, _ := json.Marshal(map[string]any{"v": 1, "type": "terminal_frame", "terminal_id": string(c.terminalID), "connection": c.id, "frame_seq": 2, "captured_at": float64(newest.At.UnixMilli()) / 1000, "frame": cloudWireFrame(newest)})
	if len(delta) >= len(full) {
		t.Fatalf("delta %d is not smaller than full frame %d", len(delta), len(full))
	}
	resized := newest
	resized.Cols++
	if _, ok := terminalDeltaPayload(c.terminalID, c, 2, resized); ok {
		t.Fatal("resize accepted as delta")
	}
	alt := newest
	alt.Modes.Alt = true
	if _, ok := terminalDeltaPayload(c.terminalID, c, 2, alt); ok {
		t.Fatal("alt transition accepted as delta")
	}
	if _, ok := terminalDeltaPayload(terminal.ID("another-terminal"), c, 2, newest); ok {
		t.Fatal("another terminal reused the prior terminal's screen base")
	}
	c.frames.deltaV1 = false
	if _, ok := terminalDeltaPayload(c.terminalID, c, 2, newest); ok {
		t.Fatal("old viewer accepted a delta")
	}
}

func TestTerminalDeltaRejectedSettlementNeverPromotesCandidate(t *testing.T) {
	l, _, c, svc, _ := terminalLifecycleFixture(t)
	c.frames.deltaV1 = true
	frame := terminal.Frame{Rev: "first", At: time.Now(), Cols: 80, Rows: 1, Lines: []string{"first"}}
	if err := l.sendTerminalFrame(context.Background(), svc, terminals.Principal{Device: c.viewer, Cloud: true}, c, c.terminalID, frame); err != nil {
		t.Fatal(err)
	}
	l.ReceiptSettled(c.frames.pendingChannel, c.frames.pendingSeq, cloudport.SettlePeerError)
	if c.frames.base != nil || c.frames.candidate != nil {
		t.Fatal("failed settlement retained a screen base")
	}
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("failed settlement left connection active")
	}
}

func TestTerminalRequestRejectsForgedShapeAndKey(t *testing.T) {
	base := `{"v":1,"type":"terminal_request","request_id":"` + testRequestID + `","connection":"` + testConnection + `","operation":"open_connection"}`
	if _, err := decodeTerminalRequest([]byte(base)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		base + ` {}`,
		`{"v":1,"type":"terminal_request","request_id":"` + testRequestID + `","connection":"` + testConnection + `","operation":"open_connection","sender":"another-viewer"}`,
		`{"v":1,"type":"terminal_request","request_id":"bad","connection":"` + testConnection + `","operation":"open_connection"}`,
		`{"v":1,"type":"terminal_request","request_id":"` + testRequestID + `","connection":"not-random","operation":"open_connection"}`,
	} {
		if _, err := decodeTerminalRequest([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if _, err := parseConnectionKey(terminalRequest{KeyID: testKeyID, Key: base64.StdEncoding.EncodeToString(key)}); err != nil {
		t.Fatalf("independent connection and key ids: %v", err)
	}
	if _, err := parseConnectionKey(terminalRequest{KeyID: testKeyID, Key: base64.StdEncoding.EncodeToString(key[:31])}); err == nil {
		t.Fatal("short key was accepted")
	}
}

func TestLocalGrantRefusalRegistersBeforeReceiptAndRetiresAfterSettlement(t *testing.T) {
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}
	connectionKey, err := domaincloud.ContentKeyFromBytes(keyBytes)
	if err != nil {
		t.Fatal(err)
	}
	h := newFakeTerminalHost(t)
	s := New(h)
	registered := false
	retired := make(chan struct{}, 1)
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "register" {
			registered = true
		} else if action == "retire" {
			retired <- struct{}{}
		}
		return nil
	}
	svc := terminals.New(nil, func(terminals.Principal) error { return terminal.Refuse(terminal.CodeForbidden, "local grant absent") })
	req := terminalRequest{RequestID: testRequestID, Operation: "open_connection", Connection: testConnection,
		KeyID: testKeyID, Key: base64.StdEncoding.EncodeToString(keyBytes)}
	s.openTerminalConnection(context.Background(), svc, terminals.Principal{Device: "viewer", Cloud: true}, req)
	if !registered {
		t.Fatal("local grant was checked before relay registration")
	}
	row, ok := h.Row(0)
	if !ok {
		t.Fatal("no encrypted refusal receipt")
	}
	env, err := domaincloud.DecodeEnvelope(row.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := env.Open(connectionKey, func(string) (ed25519.PublicKey, bool) { return h.signer.PublicKey(), true })
	if err != nil {
		t.Fatal(err)
	}
	var receipt terminalReceipt
	if err := json.Unmarshal(plain, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Status != "refused" || receipt.Error != string(terminal.CodeForbidden) {
		t.Fatalf("grant refusal: %+v", receipt)
	}
	select {
	case <-retired:
		t.Fatal("retired before receipt settlement")
	default:
	}
	s.ReceiptSettled(env.Ch, env.Seq, cloudport.SettleDelivered)
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("registration was not retired after receipt settlement")
	}
}

func TestRosterOnlyCommandSenderGetsEncryptedTerminalRefusal(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.viewerAccessFn = func(string) error { return terminal.Refuse(terminal.CodeForbidden, "not pinned") }
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := New(h)
	registered := false
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "register" {
			registered = true
		}
		return nil
	}
	svc := terminals.New(nil, func(terminals.Principal) error { return nil })
	s.openTerminalConnection(context.Background(), svc, terminals.Principal{Device: "viewer", Cloud: true},
		terminalRequest{RequestID: testRequestID, Operation: "open_connection", Connection: testConnection,
			KeyID: testKeyID, Key: base64.StdEncoding.EncodeToString(key.Bytes())})
	if !registered {
		t.Fatal("roster-only sender did not register for a keyed refusal")
	}
	row, ok := h.Row(0)
	if !ok {
		t.Fatal("roster-only connection receipt was not queued")
	}
	env, err := domaincloud.DecodeEnvelope(row.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return h.signer.PublicKey(), true })
	if err != nil {
		t.Fatal(err)
	}
	var receipt terminalReceipt
	if err := json.Unmarshal(plain, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Status != "refused" || receipt.Error != string(terminal.CodeForbidden) {
		t.Fatalf("roster-only sender: %+v", receipt)
	}
}

func TestRevokedTerminalNoticesViewerAndRefusesNextInput(t *testing.T) {
	h := newFakeTerminalHost(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: key,
		expires: time.Now().Add(time.Minute), receipts: receiptWindow{items: map[string][]byte{}}}
	svc := terminals.New(nil, func(terminals.Principal) error { t.Fatal("denied connection reached terminal access"); return nil })
	h.terminalSvcFn = func() (*terminals.Service, error) { return svc, nil }
	s := New(h)
	s.machineIncarnation = "incarnation"
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	retired := make(chan struct{}, 1)
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "retire" {
			retired <- struct{}{}
		}
		return nil
	}
	s.revokeRegisteredTerminal(context.Background(), c)
	if !c.denied {
		t.Fatal("revocation did not stop input immediately")
	}
	select {
	case <-retired:
		t.Fatal("metadata retirement overtook the queued notice")
	default:
	}
	in := cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl), Sender: "viewer",
		Plaintext: []byte(`{"v":1,"type":"terminal_request","request_id":"` + testRequestID + `","connection":"` + testConnection + `","operation":"input","terminal_id":"trm_` + strings.Join([]string{"00000000", "0000", "4000", "8000", "000000000000"}, "-") + `","client":"tab","epoch":1,"seq":1,"body":{"data":"YQ=="}}`)}
	s.handleTerminal(context.Background(), in)
	for seq, wantType := range []string{"terminal_notice", "terminal_receipt"} {
		row, ok := h.Row(uint64(seq))
		if !ok {
			t.Fatalf("missing %s", wantType)
		}
		got := openFakeReceipt(t, row, key, h.signer)
		if got["type"] != wantType {
			t.Fatalf("got %v, want %s", got, wantType)
		}
		if wantType == "terminal_receipt" && got["error"] != string(terminal.CodeForbidden) {
			t.Fatalf("not a typed refusal: %v", got)
		}
	}
	select {
	case <-retired:
		t.Fatal("metadata retirement overtook the correlated refusal")
	default:
	}
	s.ReceiptSettled("termr/machine/viewer/"+testConnection, 1, cloudport.SettleDelivered)
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("refusal settlement did not retire registration")
	}
}

func TestRevocationNoticeFailureStopsInputAndRetires(t *testing.T) {
	now := time.Now()
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: key,
		expires: now.Add(time.Minute), receipts: receiptWindow{items: map[string][]byte{}}}
	retired := make(chan struct{}, 1)
	h := newFakeTerminalHost(t)
	h.hasRelay = false
	h.nowFn = func() time.Time { return now }
	s := New(h)
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "retire" {
			retired <- struct{}{}
		}
		return nil
	}
	s.revokeRegisteredTerminal(context.Background(), c)
	if !c.denied || s.getTerminalConnection("viewer", testConnection) != nil {
		t.Fatal("failed notice left input active")
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("failed notice did not retire")
	}
}

func TestRevocationTombstoneRetiresWithoutRelayAck(t *testing.T) {
	now := time.Now()
	c := &terminalConnection{viewer: "viewer", id: testConnection, expires: now.Add(time.Minute),
		denied: true, deniedAt: now}
	retired := make(chan struct{}, 1)
	h := newFakeTerminalHost(t)
	h.nowFn = func() time.Time { return now }
	s := New(h)
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID("viewer", testConnection): c}
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "retire" {
			retired <- struct{}{}
		}
		return nil
	}
	now = now.Add(CloudTerminalRevocationRetireSecondsLimit*time.Second - time.Millisecond)
	s.sweepTerminalConnections()
	if s.getTerminalConnection("viewer", testConnection) == nil {
		t.Fatal("tombstone retired before its bound")
	}
	now = now.Add(2 * time.Millisecond)
	s.sweepTerminalConnections()
	if s.getTerminalConnection("viewer", testConnection) != nil {
		t.Fatal("unsettled notice left registration beyond tombstone")
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("relay retirement did not run")
	}
}

func TestReadonlyTerminalEffectsRefuseBeforeAnyHostIsReached(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.viewerScopeFn = func(string) (string, bool, error) { return domaincloud.ScopeReadOnly, true, nil }
	s := New(h)
	for _, operation := range []string{"open", "input", "paste", "resize", "close", "control"} {
		t.Run(operation, func(t *testing.T) {
			_, err := s.terminalOperation(context.Background(), nil, terminals.Principal{Cloud: true, Device: "viewer"}, nil,
				terminalRequest{Operation: operation, Body: json.RawMessage(`{"action":"acquire"}`)})
			if code, _ := terminal.CodeOf(err); code != "viewer_read_only" {
				t.Fatalf("effect: %v", err)
			}
		})
	}
}
