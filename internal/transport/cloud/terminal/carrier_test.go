package terminal

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

// answerAt waits for spool row seq and opens it as a read answer under the
// account content key, which is what every Session answer is sealed with.
func (f *directFixture) answerAt(t *testing.T, seq uint64) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		// A reserved spool row is visible before PublishTracked seals it.
		if row, ok := f.spool.Row(seq); ok && len(row.Sealed) != 0 {
			env, err := domaincloud.DecodeEnvelope(row.Sealed)
			if err != nil {
				t.Fatal(err)
			}
			plain, err := env.Open(f.master, func(string) (ed25519.PublicKey, bool) { return f.signer.PublicKey(), true })
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(plain, &got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("no relay row %d", seq)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// openMaster opens one carrier message as the page does: a Session answer is
// sealed under the account content key, not under a terminal connection's.
func (f *directFixture) openMaster(t *testing.T, m directMessage) (domaincloud.Envelope, map[string]any) {
	t.Helper()
	if m.T != "env" {
		t.Fatalf("got %q, want an envelope", m.T)
	}
	env, err := domaincloud.DecodeEnvelope(m.E)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := env.Open(f.master, func(string) (ed25519.PublicKey, bool) { return f.signer.PublicKey(), true })
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(plain, &got); err != nil {
		t.Fatal(err)
	}
	return env, got
}

// carrierID is a viewer-minted 22-character id, as the browser makes them.
func carrierID(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// openCarrierAnswer is the browser's half: the answer SDP opened with the key
// this offer minted for it.
func openCarrierAnswer(t *testing.T, key domaincloud.ContentKey, connection, sealed string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	clear, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(carrierAnswerAAD+connection))
	if err != nil {
		t.Fatal(err)
	}
	return string(clear)
}

// carrier opens a carrier for the fixture's viewer and returns the browser end
// and the key the offer minted, as a page with no terminal at all would.
func (f *directFixture) carrier(t *testing.T) (*testBrowser, domaincloud.ContentKey, string) {
	t.Helper()
	b, offer := newTestBrowser(t)
	return f.carrierWithOffer(t, b, offer)
}

func (f *directFixture) carrierWithOffer(t *testing.T, b *testBrowser, offer string) (*testBrowser, domaincloud.ContentKey, string) {
	t.Helper()
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	connection := carrierID(t)
	body, _ := json.Marshal(map[string]string{"sdp": offer})
	f.s.handleCarrierOffer(context.Background(), f.svc, f.p, terminalRequest{V: 1, Type: "terminal_request",
		RequestID: testRequestID, Connection: connection, Operation: carrierOfferOperation,
		KeyID: "rk-" + carrierID(t), Key: base64.StdEncoding.EncodeToString(key.Bytes()), Body: body})
	answer := f.answerAt(t, 0)
	if answer["read"] != "read:"+testRequestID || answer["status"] != float64(200) ||
		answer["session_id"] != cloudops.MachineReplySession || answer["machine_id"] != "machine" {
		t.Fatalf("the carrier answer is not a read answer: %v", answer)
	}
	got, _ := answer["body"].(map[string]any)
	if got["carrier"] != connection || got["direct_receipts"] != true {
		t.Fatalf("carrier answer body: %v", got)
	}
	sealed, _ := got["sdp_sealed"].(string)
	if sealed == "" {
		t.Fatal("the answer SDP was not sealed")
	}
	sdp := openCarrierAnswer(t, key, connection, sealed)
	if err := b.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the carrier's data channel did not open")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !f.s.directPeerOpen("viewer") {
		if time.Now().After(deadline) {
			t.Fatal("the machine did not see the carrier open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return b, key, connection
}

type interruptedCarrierSocket struct {
	net.PacketConn
	interrupted atomic.Bool
}

func (s *interruptedCarrierSocket) WriteTo(data []byte, to net.Addr) (int, error) {
	if s.interrupted.Load() {
		return len(data), nil
	}
	return s.PacketConn.WriteTo(data, to)
}

func TestACarrierRecoversOnTheSamePeerAfterTemporaryUDPLoss(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	socket := &interruptedCarrierSocket{PacketConn: conn}
	mux := webrtc.NewICEUDPMux(nil, socket)
	t.Cleanup(func() { _ = mux.Close() })
	b, offer := newTestBrowser(t, func(settings *webrtc.SettingEngine) {
		settings.SetICEUDPMux(mux)
	})
	f := newDirectFixture(t)
	t.Cleanup(f.s.closeAllDirectPeers)
	f.carrierWithOffer(t, b, offer)
	peer := f.s.direct.peer("viewer")
	if peer == nil {
		t.Fatal("the carrier did not reserve its peer")
	}

	waitICE := func(want webrtc.ICEConnectionState) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for peer.pc.ICEConnectionState() != want {
			if time.Now().After(deadline) {
				t.Fatalf("ICE is %s, want %s", peer.pc.ICEConnectionState(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	socket.interrupted.Store(true)
	waitICE(webrtc.ICEConnectionStateDisconnected)
	// Stay disconnected beyond the old eight-second failure window, then
	// restore the same UDP path without a new offer or relay socket.
	time.Sleep(10 * time.Second)
	socket.interrupted.Store(false)
	waitICE(webrtc.ICEConnectionStateConnected)
	if err := f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream,
		[]byte(`{"read":"after-recovery","status":200}`)); err != nil {
		t.Fatal(err)
	}
	env, body := f.openMaster(t, b.next(t))
	if env.Seq != 1 || body["read"] != "after-recovery" {
		t.Fatalf("recovered carrier returned sequence %d with read %v", env.Seq, body["read"])
	}
}

// A page with no terminal opens the channel by itself, its answer travels as an
// ordinary read answer, and the channel is the viewer's own: a terminal that
// borrows it and then retires does not take it away.
func TestACarrierOpensWithNoTerminalAndOutlivesOne(t *testing.T) {
	f := newDirectFixture(t)
	_, _, connection := f.carrier(t)
	if _, ok := f.spool.Row(1); ok {
		t.Fatal("the carrier answer was published twice")
	}

	// A terminal upgrade borrows it: the machine asks only that the viewer have
	// an open peer, so there is no second negotiation and no second peer.
	if !f.s.directPeerOpen("viewer") {
		t.Fatal("the carrier is not open")
	}
	f.s.direct.moveOwner("viewer", f.c.id)
	peer := f.s.direct.peer("viewer")
	peer.mu.Lock()
	owner, carrier := peer.owner, peer.carrier
	peer.mu.Unlock()
	if owner != "" || !carrier {
		t.Fatalf("a borrowed carrier took an owner: owner=%q carrier=%v", owner, carrier)
	}
	f.s.directOwnerRetired(f.c)
	if !f.s.directPeerOpen("viewer") {
		t.Fatal("a retiring terminal closed the viewer's carrier")
	}
	if connection == f.c.id {
		t.Fatal("the carrier named a terminal connection")
	}
}

// A Session answer for a request that arrived on the carrier goes to the
// carrier, in the carrier's own envelope sequence, and never to the relay.
func TestASessionAnswerOnTheCarrierNeverEntersTheSpool(t *testing.T) {
	f := newDirectFixture(t)
	b, _, _ := f.carrier(t)

	for want := uint64(1); want <= 2; want++ {
		if err := f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream,
			[]byte(`{"read":"transcript","status":200}`)); err != nil {
			t.Fatal(err)
		}
		env, body := f.openMaster(t, b.next(t))
		if env.Ch != "t/machine/session" || env.Seq != want || body["read"] != "transcript" {
			t.Fatalf("answer %d: ch=%s seq=%d %v", want, env.Ch, env.Seq, body)
		}
	}
	if _, ok := f.spool.Row(1); ok {
		t.Fatal("an answer that went to the carrier was also spooled")
	}
	if err := f.s.SendCarrierEnvelope("viewer", "s/machine/session", domaincloud.ClassStream,
		[]byte(`{"read":"transcript","status":200}`)); !errors.Is(err, cloudport.ErrNoDirectCarrier) {
		t.Fatalf("a status row on the carrier: %v", err)
	}
	if err := f.s.SendCarrierEnvelope("", "t/machine/session", domaincloud.ClassStream,
		[]byte(`{"read":"transcript","status":200}`)); !errors.Is(err, cloudport.ErrNoDirectCarrier) {
		t.Fatalf("an answer with no viewer: %v", err)
	}
	if _, ok := f.spool.Row(1); ok {
		t.Fatal("a refused direct answer fell back onto the relay")
	}
}

func TestConcurrentCarrierAnswersReachTheViewerInSequenceOrder(t *testing.T) {
	f := newDirectFixture(t)
	b, _, _ := f.carrier(t)

	firstAtSeal := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	f.h.setNow(func() time.Time {
		if calls.Add(1) == 1 {
			close(firstAtSeal)
			<-releaseFirst
		}
		return time.Now()
	})
	send := func(read string, done chan<- error) {
		done <- f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream,
			[]byte(`{"read":"`+read+`","status":200}`))
	}
	first := make(chan error, 1)
	second := make(chan error, 1)
	go send("first", first)
	select {
	case <-firstAtSeal:
	case <-time.After(3 * time.Second):
		close(releaseFirst)
		t.Fatal("the first answer did not reach the sealing boundary")
	}
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		send("second", second)
	}()
	<-secondStarted
	time.AfterFunc(250*time.Millisecond, func() { close(releaseFirst) })
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	for i, read := range []string{"first", "second"} {
		env, body := f.openMaster(t, b.next(t))
		if env.Seq != uint64(i+1) || body["read"] != read {
			t.Fatalf("received sequence %d for %v, want sequence %d for %s", env.Seq, body["read"], i+1, read)
		}
	}
}

// The channel closes when this machine has thrown the device out, and stays up
// when the machine cannot tell right now.
func TestACarrierClosesOnlyWhenItsDeviceIsDenied(t *testing.T) {
	f := newDirectFixture(t)
	f.carrier(t)
	verdict := cloudport.TerminalUnverified
	f.h.authorityFn = func(viewer string, withKey bool) (cloudport.TerminalVerdict, string) {
		return verdict, "test"
	}
	f.s.sweepDirectCarriers()
	if !f.s.directPeerOpen("viewer") {
		t.Fatal("a carrier was closed over a verdict the machine could not reach")
	}
	verdict = cloudport.TerminalDenied
	f.s.sweepDirectCarriers()
	deadline := time.Now().Add(2 * time.Second)
	for f.s.directPeerOpen("viewer") {
		if time.Now().After(deadline) {
			t.Fatal("a denied device kept its carrier")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFullTerminalIngressAnswersCarrierOfferWithBusy(t *testing.T) {
	f := newDirectFixture(t)
	f.s.requests = make(chan cloudport.TerminalInbound, CloudTerminalIngressLimit)
	f.s.refusals = make(chan cloudport.TerminalInbound, CloudTerminalRefusalsLimit)
	for i := 0; i < cap(f.s.requests); i++ {
		f.s.requests <- cloudport.TerminalInbound{}
	}
	_, offer := newTestBrowser(t)
	body, _ := json.Marshal(carrierOfferBody{SDP: offer})
	data, err := json.Marshal(terminalRequest{
		V: 1, Type: "terminal_request", RequestID: testRequestID, Connection: carrierID(t),
		Operation: carrierOfferOperation, KeyID: "rk-" + carrierID(t),
		Key: base64.StdEncoding.EncodeToString(f.key.Bytes()), Body: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.s.Deliver(cloudport.TerminalInbound{Channel: "termi/machine/viewer", Class: string(domaincloud.ClassCtl),
		Sender: "viewer", Plaintext: data, VerifiedKey: f.viewer.PublicKey()})
	select {
	case in := <-f.s.refusals:
		f.s.refuseTerminalBusy(context.Background(), in)
	default:
		t.Fatal("the full ingress did not route the offer to its refusal lane")
	}
	if _, ok := f.spool.Row(0); !ok {
		t.Fatal("the full ingress left the carrier offer unanswered")
	}
	reply := f.answerAt(t, 0)
	errBody, _ := reply["error"].(map[string]any)
	if reply["read"] != "read:"+testRequestID || reply["status"] != float64(503) || errBody["code"] != "terminal_busy" {
		t.Fatalf("the refused offer did not receive its busy answer: %v", reply)
	}
}

func TestRateLimitedCarrierOfferKeepsTheOpenChannel(t *testing.T) {
	f := newDirectFixture(t)
	b, _, _ := f.carrier(t)

	f.s.direct.mu.Lock()
	if f.s.direct.offers == nil {
		f.s.direct.offers = map[string][]time.Time{}
	}
	for len(f.s.direct.offers["viewer"]) < CloudTerminalDirectOffersPerMinuteLimit {
		f.s.direct.offers["viewer"] = append(f.s.direct.offers["viewer"], f.h.Now())
	}
	f.s.direct.mu.Unlock()

	_, offer := newTestBrowser(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(carrierOfferBody{SDP: offer})
	f.s.handleCarrierOffer(context.Background(), f.svc, f.p, terminalRequest{
		V: 1, Type: "terminal_request", RequestID: testRequestID, Connection: carrierID(t),
		Operation: carrierOfferOperation, KeyID: "rk-" + carrierID(t),
		Key: base64.StdEncoding.EncodeToString(key.Bytes()), Body: body,
	})
	refusal := f.answerAt(t, 1)
	errBody, _ := refusal["error"].(map[string]any)
	if refusal["status"] != float64(503) || errBody["code"] != "terminal_busy" {
		t.Fatalf("the first offer beyond the limit should be refused: %v", refusal)
	}
	if err := f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream,
		[]byte(`{"read":"still-open","status":200}`)); err != nil {
		t.Fatalf("a rate-limited offer took away the existing carrier: %v", err)
	}
	_, reply := f.openMaster(t, b.next(t))
	if reply["read"] != "still-open" {
		t.Fatalf("the active carrier did not deliver the Session read: %v", reply)
	}
}

// A page whose carrier died without this machine hearing it opens another.
//
// The machine keeps one carrier per viewer and gives it no idle bound, so a
// peer it still believes in is a peer nothing retires. Before this, every
// offer that page made afterwards was refused `busy` and it read over the
// relay for as long as it lived (measured 2026-10-11: 63 reads, 922-1031 ms,
// against 610 ms on the carrier it could not reopen).
func TestAPageWhoseCarrierDiedUnheardOpensAnother(t *testing.T) {
	f := newDirectFixture(t)
	first, _, firstConnection := f.carrier(t)
	stale := f.s.direct.peer("viewer")

	// The page's side is gone, and nothing told this machine: no data channel
	// close, no connection state change. `first` is deliberately left open so
	// the machine's own view of the carrier stays exactly as it was.
	b, offer := newTestBrowser(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	connection := carrierID(t)
	body, _ := json.Marshal(map[string]string{"sdp": offer})
	second := strings.Join([]string{"87654321", "4321", "4321", "8321", "cba987654321"}, "-")
	f.s.handleCarrierOffer(context.Background(), f.svc, f.p, terminalRequest{V: 1, Type: "terminal_request",
		RequestID: second, Connection: connection, Operation: carrierOfferOperation,
		KeyID: "rk-" + carrierID(t), Key: base64.StdEncoding.EncodeToString(key.Bytes()), Body: body})
	answer := f.answerAt(t, 1)
	if answer["read"] != "read:"+second || answer["status"] != float64(200) {
		t.Fatalf("the second carrier offer was not answered: %v", answer)
	}
	got, _ := answer["body"].(map[string]any)
	if got["carrier"] != connection {
		t.Fatalf("the answer named %v, want the new carrier %q", got["carrier"], connection)
	}
	if connection == firstConnection {
		t.Fatal("the new carrier reused the stale carrier's id")
	}
	sdp := openCarrierAnswer(t, key, connection, got["sdp_sealed"].(string))
	if err := b.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the replacement carrier's data channel did not open")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !f.s.directPeerOpen("viewer") {
		if time.Now().After(deadline) {
			t.Fatal("the machine did not see the replacement carrier open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	now := f.s.direct.peer("viewer")
	peers := f.s.direct.peerCount()
	if now == stale {
		t.Fatal("the stale carrier is still the viewer's peer")
	}
	if peers != 1 {
		t.Fatalf("the viewer holds %d peers, want one carrier", peers)
	}
	stale.mu.Lock()
	closed := stale.closed
	stale.mu.Unlock()
	if !closed {
		t.Fatal("the superseded carrier was left open")
	}
	_ = first
}

// A Session row this machine publishes takes every open carrier as well as the
// relay, as the very envelope the relay will deliver: the browser orders a row
// against this machine's other rows by that sequence, so the carrier is a
// second road for the envelope and not a second numbering.
func TestAPublishedSessionRowTakesTheCarrierToo(t *testing.T) {
	f := newDirectFixture(t)
	b, _, _ := f.carrier(t)

	publish := func(channel string) (uint64, []byte) {
		seq, err := f.h.PublishTracked(context.Background(), cloudport.TerminalOutbound{
			Channel: channel, Class: string(domaincloud.ClassStream),
			Payload: []byte(`{"session":{"id":"session"},"at":1}`),
		})
		if err != nil {
			t.Fatalf("%s: %v", channel, err)
		}
		row, _ := f.h.Row(seq)
		f.s.MirrorStatusRow(channel, row.Sealed)
		return seq, row.Sealed
	}
	seq, _ := publish("s/machine/session")
	env, body := f.openMaster(t, b.next(t))
	if env.Ch != "s/machine/session" || env.Seq != seq || body["at"] != float64(1) {
		t.Fatalf("the row on the carrier: ch=%s seq=%d (published %d) %v", env.Ch, env.Seq, seq, body)
	}
	if _, ok := f.spool.Row(seq); !ok {
		t.Fatal("a mirrored row was not spooled for the relay")
	}
}

// The refusal must survive the exact content-key failure that blocks the read.
func TestCarrierReportsMissingPairingWithoutDisclosingContent(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing-pin", true: "paired"}[pinned], func(t *testing.T) {
			f := newDirectFixture(t)
			b, _, _ := f.carrier(t)
			epoch, err := domaincloud.NewKeyEpoch(domaincloud.ContentKeyState{Epoch: 1, KeyID: "ms-1", Key: f.master})
			if err != nil {
				t.Fatal(err)
			}
			f.h.contentEpoch = epoch
			f.h.carrierPairingFn = func(string) bool { return !pinned }
			err = f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream, []byte(`{"secret":"must-not-leak"}`))
			if pinned && err != nil {
				t.Fatal(err)
			}
			if !pinned && !errors.Is(err, domaincloud.ErrRekey) {
				t.Fatalf("missing typed refusal: %v", err)
			}
			select {
			case raw := <-b.msgs:
				var frame map[string]any
				if err := json.Unmarshal(raw, &frame); err != nil {
					t.Fatal(err)
				}
				if !pinned && (len(frame) != 2 || frame["t"] != "read_error" || frame["code"] != "machine_pairing_required") {
					t.Fatalf("unexpected disclosure: %s", raw)
				}
				if pinned && frame["t"] != "env" {
					t.Fatalf("paired read was refused: %s", raw)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("browser received no outcome")
			}
		})
	}
}

// A roster-backed viewer has the same read authority on either transport.
func TestCarrierReadsForLegacyViewerAndStillRejectsRevocation(t *testing.T) {
	f := newDirectFixture(t)
	b, _, _ := f.carrier(t)
	epoch, err := domaincloud.NewKeyEpoch(domaincloud.ContentKeyState{Epoch: 1, KeyID: "ms-1", Key: f.master})
	if err != nil {
		t.Fatal(err)
	}
	f.h.contentEpoch = epoch
	revoked := false
	f.h.directContentFn = func(string) error {
		if revoked {
			return domaincloud.ErrRekey
		}
		return nil
	}
	if err := f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream, []byte(`{"read":"transcript","body":{"text":"synthetic"}}`)); err != nil {
		t.Fatalf("legacy viewer's answer was dropped: %v", err)
	}
	_, body := f.openMaster(t, b.next(t))
	if body["read"] != "transcript" {
		t.Fatalf("unexpected answer: %v", body)
	}
	revoked = true
	if err := f.s.SendCarrierEnvelope("viewer", "t/machine/session", domaincloud.ClassStream, []byte(`{"private":"must not leave"}`)); !errors.Is(err, domaincloud.ErrRekey) {
		t.Fatalf("revoked viewer admitted by roster fallback: %v", err)
	}
	select {
	case frame := <-b.msgs:
		t.Fatalf("revoked viewer received content: %s", frame)
	default:
	}
}

func TestDirectPeerRefusesRetiredContentKeyAtSend(t *testing.T) {
	f := newDirectFixture(t)
	epoch, err := domaincloud.NewKeyEpoch(domaincloud.ContentKeyState{Epoch: 1, KeyID: "ms-1", Key: f.master})
	if err != nil {
		t.Fatal(err)
	}
	f.h.contentEpoch = epoch
	raw, _ := json.Marshal(directMessage{T: "env", E: json.RawMessage(`{"key_id":"ms-0"}`)})
	peer := &directPeer{s: f.s, viewer: "B"}
	if err := peer.send(raw); err != domaincloud.ErrKeyEpochRegress {
		t.Fatalf("retired frame reached carrier: %v", err)
	}
}

func TestCarrierOfferRefusesUnpairedViewerBeforeOpeningPeer(t *testing.T) {
	f := newDirectFixture(t)
	t.Cleanup(f.s.closeAllDirectPeers)
	epoch, err := domaincloud.NewKeyEpoch(domaincloud.ContentKeyState{Epoch: 1, KeyID: "ms-1", Key: f.master})
	if err != nil {
		t.Fatal(err)
	}
	f.h.contentEpoch = epoch
	f.h.carrierPairingFn = func(string) bool { return true }

	_, offer := newTestBrowser(t)
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	connection := carrierID(t)
	body, _ := json.Marshal(map[string]string{"sdp": offer})
	f.s.handleCarrierOffer(context.Background(), f.svc, f.p, terminalRequest{V: 1, Type: "terminal_request",
		RequestID: testRequestID, Connection: connection, Operation: carrierOfferOperation,
		KeyID: "rk-" + carrierID(t), Key: base64.StdEncoding.EncodeToString(key.Bytes()), Body: body})

	answer := f.answerAt(t, 0)
	if answer["read"] != "read:"+testRequestID || answer["status"] != float64(403) {
		t.Fatalf("unexpected refusal answer: %v", answer)
	}
	errObj, _ := answer["error"].(map[string]any)
	if errObj["code"] != "machine_pairing_required" {
		t.Fatalf("unexpected refusal code: %v", answer)
	}
	if peer := f.s.direct.peer("viewer"); peer != nil {
		t.Fatalf("unpaired viewer opened a direct peer before refusal: %+v", peer)
	}
}
