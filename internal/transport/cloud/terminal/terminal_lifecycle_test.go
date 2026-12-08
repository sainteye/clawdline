package terminal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func terminalLifecycleFixture(t *testing.T) (*Service, *fakeTerminalHost, *terminalConnection, *terminals.Service, <-chan struct{}) {
	t.Helper()
	h := newFakeTerminalHost(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &terminalConnection{viewer: "viewer", id: testConnection, keyID: testKeyID, key: key,
		expires: time.Now().Add(time.Minute), terminalID: terminal.NewID(), client: "tab",
		receipts: receiptWindow{items: map[string][]byte{}}}
	svc := terminals.New(&stillCloudHost{}, func(terminals.Principal) error { return nil })
	h.terminalSvcFn = func() (*terminals.Service, error) { return svc, nil }
	s := New(h)
	s.terminals.connections = map[string]*terminalConnection{terminalConnectionID(c.viewer, c.id): c}
	retired := make(chan struct{}, 2)
	s.terminals.metadata = func(_ context.Context, action string, _ *terminalConnection) error {
		if action == "retire" {
			retired <- struct{}{}
		}
		return nil
	}
	return s, h, c, svc, retired
}

func TestRejectedCloudFrameRetiresConnectionInsteadOfRetrying(t *testing.T) {
	l, spool, c, svc, retired := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	frame := terminal.Frame{Rev: "still", At: time.Now(), Lines: []string{"$ "}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, frame); err != nil {
		t.Fatal(err)
	}
	if !c.frames.pending {
		t.Fatal("frame is not awaiting relay settlement")
	}
	l.ReceiptSettled("term/machine/viewer/"+c.id, c.frames.pendingSeq, cloudport.SettlePeerError)
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("rejected frame retained its connection")
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("rejected frame did not retire relay registration")
	}
	before := spool.NextSequence()
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, frame); err == nil {
		t.Fatal("rejected connection sent another frame")
	}
	if spool.NextSequence() != before {
		t.Fatal("rejected frame was retried")
	}
}

func TestRateLimitedCloudFrameKeepsConnectionForNewestScreen(t *testing.T) {
	l, _, c, svc, retired := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	first := terminal.Frame{Rev: "first", At: time.Now(), Lines: []string{"first"}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, first); err != nil {
		t.Fatal(err)
	}
	channel, seq := c.frames.pendingChannel, c.frames.pendingSeq
	l.ReceiptSettled(channel, seq, cloudport.SettleRateLimited)
	if l.getTerminalConnection(c.viewer, c.id) != c {
		t.Fatal("temporary frame limit retired connection")
	}
	if c.frames.pending || c.frames.candidate != nil || c.frames.base != nil {
		t.Fatal("rejected frame remained pending or became delta base")
	}
	select {
	case <-retired:
		t.Fatal("temporary frame limit retired registration")
	default:
	}
	newest := terminal.Frame{Rev: "newest", At: time.Now(), Lines: []string{"newest"}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, newest); err != nil {
		t.Fatal(err)
	}
	if !c.frames.pending || c.frames.pendingSeq == seq {
		t.Fatal("newest screen was not sent")
	}
}

func TestPendingCloudFrameRequestsRetryInsteadOfDroppingNewScreen(t *testing.T) {
	l, _, c, svc, _ := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	first := terminal.Frame{Rev: "first", At: time.Now(), Lines: []string{"first"}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, first); err != nil {
		t.Fatal(err)
	}
	second := terminal.Frame{Rev: "second", At: time.Now(), Lines: []string{"second"}}
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, second); !errors.Is(err, terminals.ErrFrameDeferred) {
		t.Fatalf("pending frame outcome = %v", err)
	}
	l.ReceiptSettled("term/machine/viewer/"+c.id, c.frames.pendingSeq, cloudport.SettleDelivered)
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID, second); err != nil {
		t.Fatal(err)
	}
	if c.frames.publishedSeq != 2 {
		t.Fatalf("latest frame sequence = %d", c.frames.publishedSeq)
	}
}

func TestReleasedListConnectionRetiresAfterReceiptSettles(t *testing.T) {
	l, _, c, svc, retired := terminalLifecycleFixture(t)
	result, err := l.terminalOperation(context.Background(), svc, terminals.Principal{Device: c.viewer, Cloud: true}, c,
		terminalRequest{Operation: "release_connection"})
	if err != nil || result == nil {
		t.Fatalf("release operation: %v, %v", result, err)
	}
	if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
		RequestID: testRequestID, Connection: c.id, Operation: "release_connection", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if l.getTerminalConnection(c.viewer, c.id) == nil {
		t.Fatal("connection retired before release receipt settled")
	}
	var settled string
	for id := range l.terminals.retireAfterReceipt {
		settled = id
	}
	if settled == "" {
		t.Fatal("release receipt was not tracked for retirement")
	}
	const channel = "termr/machine/viewer/"
	seq, err := strconv.ParseUint(strings.TrimPrefix(settled, channel+c.id+"/"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	l.ReceiptSettled(channel+c.id, seq, cloudport.SettleDelivered)
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("released connection still consumes a viewer slot")
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("relay registration was not retired")
	}
}

func TestRejectedOpenReceiptNeverStartsTerminalFrames(t *testing.T) {
	l, spool, c, svc, retired := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	if err := l.watchTerminal(context.Background(), svc, p, c, c.terminalID, c.client); err != nil {
		t.Fatal(err)
	}
	if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
		RequestID: testRequestID, Connection: c.id, Operation: "open", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if !c.receipts.watchPending || c.watchReady == nil {
		t.Fatal("first frame was not gated by the receipt")
	}
	if _, ok := spool.Row(1); ok {
		t.Fatal("frame preceded receipt acknowledgement")
	}
	l.ReceiptSettled("termr/machine/viewer/"+c.id, c.receipts.watchSeq, cloudport.SettlePeerError)
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("rejected receipt did not retire")
	}
	if _, ok := spool.Row(1); ok {
		t.Fatal("rejected receipt released a frame")
	}
}

func TestUnconfirmedCloudConnectionReleasesViewerSlot(t *testing.T) {
	l, _, c, _, retired := terminalLifecycleFixture(t)
	c.unconfirmedDeadline = time.Now().Add(-time.Second)
	l.sweepTerminalConnections()
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("unconfirmed connection kept its viewer slot")
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("unconfirmed registration was not retired")
	}
}

func TestRelayDeliveredFrameDoesNotConfirmViewerConnection(t *testing.T) {
	l, _, c, svc, retired := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	c.unconfirmedDeadline = time.Now().Add(time.Second)
	if err := l.sendTerminalFrame(context.Background(), svc, p, c, c.terminalID,
		terminal.Frame{Rev: "still", At: time.Now(), Lines: []string{"$ "}}); err != nil {
		t.Fatal(err)
	}
	l.ReceiptSettled("term/machine/viewer/"+c.id, c.frames.pendingSeq, cloudport.SettleDelivered)
	l.terminals.mu.Lock()
	deadline := c.unconfirmedDeadline
	l.terminals.mu.Unlock()
	if deadline.IsZero() {
		t.Fatal("relay delivery cleared viewer confirmation deadline")
	}
	l.terminals.mu.Lock()
	c.unconfirmedDeadline = time.Now().Add(-time.Second)
	l.terminals.mu.Unlock()
	l.sweepTerminalConnections()
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("unobserved frame kept relay registration")
	}
}

func TestTerminalOpeningReceiptNeedsSubsequentViewerRequest(t *testing.T) {
	for _, operation := range []string{"open", "read", "rekey_connection"} {
		t.Run(operation, func(t *testing.T) {
			l, _, c, _, retired := terminalLifecycleFixture(t)
			c.unconfirmedDeadline = time.Time{}
			if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
				RequestID: testRequestID, Connection: c.id, Operation: operation, Status: "ok"}); err != nil {
				t.Fatal(err)
			}
			l.terminals.mu.Lock()
			deadline := c.unconfirmedDeadline
			l.terminals.mu.Unlock()
			if deadline.IsZero() {
				t.Fatal("opening receipt did not arm viewer confirmation deadline")
			}
			l.terminals.mu.Lock()
			c.unconfirmedDeadline = time.Now().Add(-time.Second)
			l.terminals.mu.Unlock()
			l.sweepTerminalConnections()
			select {
			case <-retired:
			case <-time.After(time.Second):
				t.Fatal("unconfirmed receipt kept relay registration")
			}
		})
	}
}

func TestUnacknowledgedFirstFrameReceiptExpiresWithoutFrame(t *testing.T) {
	l, spool, c, svc, retired := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	if err := l.watchTerminal(context.Background(), svc, p, c, c.terminalID, c.client); err != nil {
		t.Fatal(err)
	}
	if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
		RequestID: testRequestID, Connection: c.id, Operation: "read", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	l.terminals.mu.Lock()
	c.receipts.watchDeadline = time.Now().Add(-time.Second)
	l.terminals.mu.Unlock()
	l.sweepTerminalConnections()
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("lost receipt kept relay registration")
	}
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("lost receipt kept the connection")
	}
	if _, ok := spool.Row(1); ok {
		t.Fatal("lost receipt released a frame")
	}
}

func TestRekeyReceiptStartsInheritedWatchAfterDelivery(t *testing.T) {
	l, spool, c, _, _ := terminalLifecycleFixture(t)
	c.rekeyPending = true
	if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
		RequestID: testRequestID, Connection: c.id, Operation: "rekey_connection", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if !c.receipts.rekeyPending {
		t.Fatal("rekey receipt is not tracked")
	}
	if _, ok := spool.Row(1); ok {
		t.Fatal("new frame preceded rekey receipt acknowledgement")
	}
	l.ReceiptSettled("termr/machine/viewer/"+c.id, c.receipts.rekeySeq, cloudport.SettleDelivered)
	deadline := time.After(time.Second)
	for {
		// A reservation exists before sealing; only Ready publishes the envelope.
		if row, ok := spool.Row(1); ok && true {
			env, err := domaincloud.DecodeEnvelope(row.Sealed)
			if err != nil {
				t.Fatal(err)
			}
			plain, err := env.Open(c.key, func(string) (ed25519.PublicKey, bool) { return spool.signer.PublicKey(), true })
			if err != nil {
				t.Fatal(err)
			}
			var frame struct {
				TerminalID string `json:"terminal_id"`
				FrameSeq   uint64 `json:"frame_seq"`
				Frame      struct {
					Lines []string `json:"lines"`
				} `json:"frame"`
			}
			if err := json.Unmarshal(plain, &frame); err != nil {
				t.Fatal(err)
			}
			if env.Ch != "term/machine/viewer/"+c.id || frame.FrameSeq != 1 || frame.TerminalID != string(c.terminalID) || len(frame.Frame.Lines) != 1 {
				t.Fatalf("rekey did not inherit and sign a full first frame: %+v", frame)
			}
			l.closeTerminalConnection(c)
			return
		}
		select {
		case <-deadline:
			t.Fatal("rekey receipt did not release a complete first frame")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestRekeyBodyUsesFixedEnvelopeFields(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"old_connection": testConnection})
	request := terminalRequest{V: 1, Type: "terminal_request", RequestID: testRequestID,
		Connection: "AQEBAQEBAQEBAQEBAQEBAQ", Operation: "rekey_connection", KeyID: testKeyID,
		Key: base64.StdEncoding.EncodeToString(key), Body: body}
	raw, _ := json.Marshal(request)
	if _, err := decodeTerminalRequest(raw); err != nil {
		t.Fatal(err)
	}
	raw = append(raw[:len(raw)-1], []byte(`,"previous_connection":"`+testConnection+`"}`)...)
	if _, err := decodeTerminalRequest(raw); err == nil {
		t.Fatal("obsolete top-level previous_connection was admitted")
	}
}

func TestRekeyNeedsSameViewerAndLiveInheritedTerminal(t *testing.T) {
	l, _, c, _, _ := terminalLifecycleFixture(t)
	req := terminalRequest{Connection: "AQEBAQEBAQEBAQEBAQEBAQ", Operation: "rekey_connection",
		Body: json.RawMessage(`{"old_connection":"` + testConnection + `"}`)}
	old, code := l.terminalRekeySource("viewer", req)
	if code != "" || old != c || !old.terminalID.Valid() || old.client != "tab" {
		t.Fatalf("valid old connection was not inherited: old=%p code=%s", old, code)
	}
	if old, code := l.terminalRekeySource("another-viewer", req); old != nil || code != string(terminal.CodeInvalid) {
		t.Fatal("another viewer inherited a terminal connection")
	}
	if old, code := l.terminalRekeySource("viewer", terminalRequest{Connection: req.Connection,
		Body: json.RawMessage(`{"old_connection":"` + testConnection + `","extra":true}`)}); old != nil || code != string(terminal.CodeInvalid) {
		t.Fatal("rekey accepted an expanded body")
	}
	l.terminals.mu.Lock()
	c.denied = true
	l.terminals.mu.Unlock()
	if old, code := l.terminalRekeySource("viewer", req); old != nil || code != string(terminal.CodeInvalid) {
		t.Fatal("revoked old connection was inherited")
	}
}

func TestCaptureWithoutClientKeepsLeaseIdentityForRekey(t *testing.T) {
	l, _, c, svc, _ := terminalLifecycleFixture(t)
	p := terminals.Principal{Device: c.viewer, Cloud: true}
	if err := l.watchTerminal(context.Background(), svc, p, c, c.terminalID, ""); err != nil {
		t.Fatal(err)
	}
	l.terminals.mu.Lock()
	client := c.client
	l.terminals.mu.Unlock()
	if client != "tab" {
		t.Fatalf("capture erased lease client: %q", client)
	}
	l.closeTerminalConnection(c)
}

func TestActivationRetiresOldConnectionOnlyAfterDeliveredReceipt(t *testing.T) {
	for _, kind := range []cloudport.SettleKind{cloudport.SettleDelivered, cloudport.SettlePeerError} {
		t.Run(string(kind), func(t *testing.T) {
			l, _, c, _, retired := terminalLifecycleFixture(t)
			old := &terminalConnection{viewer: c.viewer, id: "AQEBAQEBAQEBAQEBAQEBAQ", keyID: c.keyID,
				key: c.key, expires: time.Now().Add(time.Minute), terminalID: c.terminalID, client: c.client}
			l.terminals.mu.Lock()
			l.terminals.connections[terminalConnectionID(old.viewer, old.id)] = old
			l.terminals.mu.Unlock()
			c.rekeyPending = true
			if err := l.sendTerminalReceipt(context.Background(), c, terminalReceipt{V: 1, Type: "terminal_receipt",
				RequestID: testRequestID, Connection: c.id, Operation: "activate_connection", Status: "ok",
				Result: map[string]any{"connection": c.id, "retired_connection": old.id}}); err != nil {
				t.Fatal(err)
			}
			if l.getTerminalConnection(old.viewer, old.id) == nil {
				t.Fatal("old connection retired before receipt delivery")
			}
			select {
			case <-retired:
				t.Fatal("retire metadata overtook receipt")
			default:
			}
			l.ReceiptSettled("termr/machine/viewer/"+c.id, c.receipts.activateSeq, kind)
			if kind == cloudport.SettleDelivered {
				if l.getTerminalConnection(old.viewer, old.id) != nil {
					t.Fatal("delivered activation kept old connection")
				}
				if c.rekeyPending {
					t.Fatal("delivered activation did not complete rekey")
				}
			} else {
				if l.getTerminalConnection(old.viewer, old.id) == nil {
					t.Fatal("lost activation destroyed old connection")
				}
				if l.getTerminalConnection(c.viewer, c.id) != nil {
					t.Fatal("rejected activation kept new connection")
				}
			}
		})
	}
}

func TestRelayDepartureDropsOnlyItsConnectionWithoutClosingTheHost(t *testing.T) {
	l, _, c, svc, retired := terminalLifecycleFixture(t)
	cancelled := make(chan struct{})
	c.watchCancel = func() { close(cancelled) }
	c.frames.base = &terminal.Frame{Rev: "base"}
	l.ConnectionGone("other-viewer", c.id)
	if l.getTerminalConnection(c.viewer, c.id) != c {
		t.Fatal("another viewer's departure removed this connection")
	}
	l.ConnectionGone(c.viewer, c.id)
	if l.getTerminalConnection(c.viewer, c.id) != nil {
		t.Fatal("departed viewer still occupies a connection slot")
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("departed viewer's frame watch kept running")
	}
	select {
	case <-retired:
		t.Fatal("echoed retirement back to the relay")
	default:
	}
	// The fixture's host has no Close implementation: closing its shell would panic.
	if svc == nil || c.frames.base != nil {
		t.Fatal("connection cleanup did not release its frame state")
	}
	l.ConnectionGone(c.viewer, c.id) // Repeated notification is harmless.
}

func TestStaleFailedReceiptFromReplacedConnectionDoesNotKillReplacement(t *testing.T) {
	l, _, oldConn, _, _ := terminalLifecycleFixture(t)
	channel := terminalReceiptChannel("machine", oldConn)
	// Publish a receipt on the old connection and record its spool sequence.
	if err := l.sendTerminalReceipt(context.Background(), oldConn, terminalReceipt{
		V: 1, Type: "terminal_receipt", RequestID: "req-old", Connection: oldConn.id,
		Operation: "input", Status: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	var oldSeq uint64
	for seq := range oldConn.receipts.ops {
		oldSeq = seq
	}
	// Replace the connection instance on the same viewer/connection id.
	replacement := &terminalConnection{
		id: oldConn.id, viewer: oldConn.viewer, key: oldConn.key, keyID: oldConn.keyID,
		expires: time.Now().Add(time.Minute),
	}
	l.terminals.mu.Lock()
	l.terminals.connections[terminalConnectionID(oldConn.viewer, oldConn.id)] = replacement
	l.terminals.mu.Unlock()

	// A late failed settlement belonging to oldConn must not drop replacement.
	l.ReceiptSettled(channel, oldSeq, cloudport.SettleViewerOffline)
	if got := l.getTerminalConnection(oldConn.viewer, oldConn.id); got != replacement {
		t.Fatalf("stale failed receipt killed replacement connection: got=%v want=%v", got, replacement)
	}
}
