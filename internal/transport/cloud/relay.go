package cloud

// The relay, behind the seam.
//
// `Service` (cloud.go) was written against an interface so that the operation
// half could be built before a socket existed, and `Fake` is the other
// implementation. This is the real one: requests arrive as decrypted envelopes
// from `internal/adapters/cloud`'s transport, and an answer is reserved on the
// spool, sealed once, and handed to the drain worker that owns the socket.
//
// Two rules are carried over from the connection half and are the reason this
// file is not three lines:
//
//   - **The inbound callback must not block.** It is called on the socket's
//     read loop, so a slow bridge would stop the line reading acks and
//     keepalives. Requests go into a buffered channel, and a full channel
//     refuses the new request and keeps every one it already took (limits
//     N20). It used to drop the oldest instead, and the person who sent that
//     one was never told: a request is somebody's instruction, and the only
//     honest answer to one that cannot be taken is "busy, try again", sent to
//     the person who asked. The refusal is answered by Service, off this
//     loop, through a small lane of its own; a refusal that cannot get even
//     into that lane is the one case nobody hears about, and it is counted.
//   - **A sequence is spent when it is sealed.** The spool hands one out, the
//     envelope is sealed against it, and a re-send re-sends those exact bytes.
//     Nothing here re-seals.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// How many decrypted requests may wait for the bridge is the capacity
// register's `cloud.relay_queue` row: 64 unless an override lowers it.
//
// It is small on purpose. A Cloud request is a person tapping something, and a
// hundred of them behind a bridge that has stopped answering is not a backlog
// worth keeping — it is a minute of stale taps that will all fire at once.

// Relay is the Transport implementation backed by a real relay connection.
type Relay struct {
	// Transport is the live line. Publish writes through it.
	Transport *adaptercloud.Transport
	// Spool hands out sequences and owns the re-send window.
	Spool *adaptercloud.Spool
	// MachineID is the `sender` every answer is signed as.
	MachineID string
	// Signer and Secret seal the answer: the device key signs, the account
	// master secret encrypts. The two roles are separate and must not be
	// conflated (`domain/cloud/keys.go`).
	Signer domaincloud.DeviceKey
	Secret domaincloud.ContentKey
	// KeyID is the content key's id on the wire, `ms-1`.
	KeyID string
	// Keys, when set, is the content-key authority and replaces Secret and
	// KeyID: every master-key seal reads one state from it and holds its
	// fence from reservation to the mirror, so a cutover can neither tear a
	// key from its id nor overtake a row it has not retired. Nil keeps the
	// trusted legacy pair above. A terminal answer's rk-* key is never
	// Keys' (docs/security/content-key-runtime.md).
	Keys *domaincloud.KeyEpoch
	// Now exists so a test can drive the clock.
	Now func() time.Time
	// Log is one line per refused request. Nil is silence.
	Log func(format string, args ...any)
	// Depth is how many requests may wait; zero is the register's default.
	Depth int
	// Audience is told the sender of every envelope this machine receives,
	// before anything is decided about the request itself. It is how the
	// publisher learns that a viewer is out there holding nothing
	// (`Publisher.Seen`); a refused request proves that just as well as an
	// answered one, so it is called on the way in rather than on the way out.
	// Nil is nobody listening.
	Audience func(sender string)
	// Terminal receives signed, decrypted termi envelopes on its own lane.
	// Terminal traffic never consumes the ordinary Cloud request queue.
	Terminal func(Inbound)
	// Direct writes one sealed answer to a viewer's direct carrier. It is set
	// when this machine has carriers at all; a nil one, or one that answers an
	// error, sends the answer nowhere, which is the honest outcome — a direct
	// read's page is not subscribed to the relay channel, so an answer put
	// there would spend a spool row and reach nobody. The page asks again on
	// the relay when its carrier goes (docs/cloud-terminal-wire.md).
	Direct func(viewer, channel string, class domaincloud.Class, payload []byte) error

	// MirrorStatus puts one sealed Session row on every open carrier as well.
	// It is set by the link, and it is not a route: the row goes to the relay
	// exactly as it always did, and this is a second road for the same
	// envelope. A nil hook means this machine has no carriers.
	MirrorStatus func(channel string, sealed []byte)

	once     sync.Once
	requests chan Inbound
	// refusals is the requests the queue turned away, waiting to be told so.
	refusals chan Inbound

	mu sync.Mutex
	// refused is requests turned away at a full queue; unanswered is those
	// of them that could not be told, which are the only ones that reached
	// nobody.
	refused    int
	unanswered int
	lastAt     time.Time
}

// refusalLane is how many turned-away requests may wait for their refusal to
// be sealed and sent. A refusal is quick to answer — no route is asked — so
// this fills only when the relay is sending nothing at all, and then one more
// busy answer would not leave either.
const refusalLane = 16

// ErrRelayNotReady is what Publish answers before Start has run.
var ErrRelayNotReady = errors.New("this relay has no queue yet")

// ErrNoDirectCarrier is what Publish answers for an answer owed to a carrier
// this machine no longer has. Nothing is retried onto the relay: the page that
// asked over its carrier is not subscribed to the answer's relay channel, and
// it asks again there itself when the carrier goes.
var ErrNoDirectCarrier = errors.New("this viewer has no direct carrier for its answer")

func (r *Relay) start() {
	r.once.Do(func() {
		r.requests = make(chan Inbound, r.depth())
		r.refusals = make(chan Inbound, refusalLane)
	})
}

func (r *Relay) depth() int {
	if r.Depth > 0 {
		return r.Depth
	}
	return int(capacity.Default(capacity.CloudRelayQueue))
}

// Requests is the channel Service.Run reads.
func (r *Relay) Requests() <-chan Inbound {
	r.start()
	return r.requests
}

// Deliver is what the transport's Inbound callback calls. It never blocks.
func (r *Relay) Deliver(envelope domaincloud.Envelope, plaintext []byte, verifiedKey ed25519.PublicKey) {
	r.deliver(envelope, plaintext, verifiedKey, false)
}

// DeliverDirect is Deliver for an envelope that came off the sender's own
// direct carrier. The request takes the same queue, the same bridge and the
// same authorization; only where its answer goes differs.
func (r *Relay) DeliverDirect(envelope domaincloud.Envelope, plaintext []byte, verifiedKey ed25519.PublicKey) {
	r.deliver(envelope, plaintext, verifiedKey, true)
}

// DeliverTraced is Deliver or DeliverDirect carrying the transport phase's
// connection-health correlation (adaptercloud.Options.InboundTraced).
func (r *Relay) DeliverTraced(envelope domaincloud.Envelope, plaintext []byte, verifiedKey ed25519.PublicKey, correlation string, direct bool, frameStarted time.Time) {
	r.deliverCorrelated(envelope, plaintext, verifiedKey, direct, correlation, frameStarted)
}

func (r *Relay) deliver(envelope domaincloud.Envelope, plaintext []byte, verifiedKey ed25519.PublicKey, direct bool) {
	r.deliverCorrelated(envelope, plaintext, verifiedKey, direct, "", time.Time{})
}

func (r *Relay) deliverCorrelated(envelope domaincloud.Envelope, plaintext []byte, verifiedKey ed25519.PublicKey, direct bool, correlation string, frameStarted time.Time) {
	r.start()
	in := Inbound{
		ReceivedAt:   time.Now(),
		FrameStarted: frameStarted,
		Correlation:  correlation,
		Channel:      envelope.Ch,
		Class:        string(envelope.Class),
		Sender:       envelope.Sender,
		Sequence:     envelope.Seq,
		Plaintext:    plaintext,
		VerifiedKey:  verifiedKey,
		Direct:       direct,
	}
	if r.Audience != nil {
		r.Audience(envelope.Sender)
	}
	if strings.HasPrefix(in.Channel, "termi/") {
		if r.Terminal != nil {
			r.Terminal(in)
		}
		return
	}
	select {
	case r.requests <- in:
		return
	default:
	}
	// The queue is full. Nothing already in it is let go: the new request is
	// refused, and Service tells its sender so.
	r.mu.Lock()
	r.refused++
	r.lastAt = r.now()
	r.mu.Unlock()
	select {
	case r.refusals <- in:
		r.logf("cloud: the request queue is full (%d waiting); refused a request from %s seq=%d, and its sender is told to retry",
			cap(r.requests), in.Sender, in.Sequence)
	default:
		r.Unanswered(in, "the refusal lane is full as well")
	}
}

// Refused is the requests the queue turned away, for Service to answer.
func (r *Relay) Refused() <-chan Inbound {
	r.start()
	return r.refusals
}

// QueueDepth is how many requests may wait, which a refusal's detail says.
func (r *Relay) QueueDepth() int {
	r.start()
	return cap(r.requests)
}

// Unanswered counts a refused request whose sender could not be told, and
// says why: the one way a request here still reaches nobody.
func (r *Relay) Unanswered(in Inbound, why string) {
	r.mu.Lock()
	r.unanswered++
	r.lastAt = r.now()
	r.mu.Unlock()
	r.logf("cloud: a request from %s seq=%d was refused at a full queue and its sender could not be told: %s",
		in.Sender, in.Sequence, why)
}

// Close ends Service.Run.
func (r *Relay) Close() {
	r.start()
	close(r.requests)
	close(r.refusals)
}

// Refusals is how many requests the queue turned away, and how many of those
// senders were never told, for the status route.
func (r *Relay) Refusals() (refused, unanswered int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refused, r.unanswered
}

// Queue is the `cloud.relay_queue` row: requests waiting now, how many may,
// and what the queue did at its limit — refused, and dropped for the refusals
// nobody heard. A length is a moment's reading of a queue another goroutine
// drains; it is what a gauge is.
func (r *Relay) Queue() (waiting, depth int, counters capacity.Counters) {
	r.start()
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests), cap(r.requests), capacity.Counters{
		Refused: int64(r.refused), Dropped: int64(r.unanswered), LastActionAt: r.lastAt,
	}
}

// Publish seals one answer and queues it on the spool.
//
// It does not write to the socket: the spool's drain worker does, and it is the
// one writer so that a reconnect re-sends what was never answered in sequence
// order. What this returns is whether the answer was *accepted for delivery*,
// which is a different fact from whether it arrived — the relay's ack is, and
// the status counters carry it.
func (r *Relay) Publish(ctx context.Context, out Outbound) error {
	_, err := r.PublishTracked(ctx, out)
	return err
}

// PublishTracked returns the envelope sequence so a terminal refusal can
// retire its relay registration only after that specific receipt is settled.
func (r *Relay) PublishTracked(ctx context.Context, out Outbound) (uint64, error) {
	if r.Transport == nil || r.Spool == nil {
		return 0, ErrRelayNotReady
	}
	classes, ok := domaincloud.ChannelClasses(out.Channel)
	if !ok || len(classes) == 0 {
		return 0, errors.New("that is not a channel this build knows: " + out.Channel)
	}
	if err := domaincloud.ProducibleChannel(out.Channel); err != nil {
		return 0, err
	}
	class := domaincloud.Class(out.Class)
	if out.Class == "" {
		class = classes[0]
	}
	// An answer to a request that arrived on a carrier is sealed by the
	// carrier, against the carrier's own envelope sequence, and never enters
	// the spool: the spool exists to re-send what the relay did not
	// acknowledge, and a data channel either delivers an answer or is gone.
	//
	// Its phase stops at the carrier's write: what the carrier does after is
	// the carrier's, and no relay receipt stands for a direct answer.
	if out.Direct {
		if r.Direct == nil || out.Reply.Sender == "" {
			return 0, ErrNoDirectCarrier
		}
		h := connectionhealth.StartCarried(ctx, connectionhealth.StageHandlerCompleted, connectionhealth.LocRelayDirect)
		err := r.Direct(out.Reply.Sender, out.Channel, class, out.Payload)
		h.End(err == nil)
		return 0, err
	}
	if r.Keys == nil {
		return r.publishSealed(ctx, out, class, r.Secret, r.keyID())
	}
	var seq uint64
	err := r.Keys.Use(func(state domaincloud.ContentKeyState) error {
		var err error
		seq, err = r.publishSealed(ctx, out, class, state.Key, state.KeyID)
		return err
	})
	return seq, err
}

// publishSealed reserves, labels, seals and queues one relay answer under
// key and keyID, which a terminal answer replaces with its connection's own.
func (r *Relay) publishSealed(ctx context.Context, out Outbound, class domaincloud.Class, key domaincloud.ContentKey, keyID string) (uint64, error) {
	if strings.HasPrefix(out.Channel, "term/") || strings.HasPrefix(out.Channel, "termd/") || strings.HasPrefix(out.Channel, "termr/") {
		if !out.Key.Valid() || !strings.HasPrefix(out.KeyID, "rk-") {
			return 0, errors.New("a terminal answer needs its connection key")
		}
		key, keyID = out.Key, out.KeyID
	}

	kind := adaptercloud.SpoolChannel(strings.SplitN(out.Channel, "/", 2)[0])
	// The answer's own phase, under the handler's correlation when its
	// context carries one (connectionhealth.WithCorrelation). It begins
	// before the spool's lock, so a reservation that never gets it is seen at
	// cloud.relay.reserve, and it ends once the row is queued: the drain's
	// writes are later phases of the same correlation, kept on the row.
	h := connectionhealth.StartCarried(ctx, connectionhealth.StageHandlerCompleted, connectionhealth.LocRelayReserve)
	queued := false
	defer func() { h.End(queued) }()
	var (
		seq uint64
		err error
	)
	// A `t/` answer is a command's reply, not a snapshot: two answers to two
	// different reads on one session are two facts, and coalescing them would
	// settle one waiter with the other's payload. Only `s/` and `orch/` carry
	// a whole current value, and only those are reserved as latest-value.
	reserved := botreadtrace.Measure(ctx, "response_reserve")
	switch {
	case out.Refusal:
		// The sentence that says this channel is full, admitted under the
		// reserve. It is never coalesced: a snapshot may be replaced by a
		// newer snapshot, and a refusal is not a value, it is the only thing
		// the waiter is going to get.
		seq, err = r.Spool.ReserveRefusal(kind, out.Channel, out.Channel, len(out.Payload))
	case kind.IsLatestValue():
		seq, err = r.Spool.ReserveLatestValue(kind, out.Channel, out.Channel, len(out.Payload))
	default:
		seq, err = r.Spool.ReserveAnswer(kind, out.Channel, out.Channel, len(out.Payload), out.Headroom)
	}
	if err != nil {
		reserved()
		return 0, err
	}
	if err := r.Spool.LabelKey(seq, keyID); err != nil {
		reserved()
		return 0, err
	}

	reserved()
	_ = h.Step(connectionhealth.StageHandlerCompleted, connectionhealth.LocRelaySeal)
	seal := botreadtrace.Measure(ctx, "response_seal")
	now := r.now()
	envelope, err := domaincloud.Seal(out.Payload, domaincloud.SealParams{
		Ch:     out.Channel,
		Seq:    seq,
		Ts:     uint64(now.UnixMilli()),
		Class:  class,
		KeyID:  keyID,
		Sender: r.MachineID,
		Key:    key,
		Signer: r.Signer,
		Rand:   rand.Reader,
	})
	if err != nil {
		seal()
		return 0, err
	}
	sealed, err := envelope.CanonicalJSON()
	seal()
	if err != nil {
		return 0, err
	}
	_ = h.Step(connectionhealth.StageResponseSealed, connectionhealth.LocRelaySpoolSeal)
	spool := botreadtrace.Measure(ctx, "response_spool")
	err = r.Spool.SealCorrelated(seq, sealed, now, connectionhealth.CarriedCorrelation(ctx))
	spool()
	if err != nil {
		return 0, err
	}
	botreadtrace.SetResponseSequence(ctx, seq)
	_ = h.Progress(connectionhealth.StageSpoolQueued)
	queued = true
	h.End(true)
	// A Session row the relay is about to deliver also goes straight to every
	// viewer whose carrier is open. It is the same envelope under the same
	// number, so a page may read it from either road and the row is ordered
	// against this machine's others either way (`mirrorStatusRow`).
	if r.MirrorStatus != nil && mirroredStatusChannel(out.Channel) {
		r.MirrorStatus(out.Channel, sealed)
	}
	return seq, nil
}

// mirroredStatusChannel is one Session's row, the only channel a carrier
// carries besides a read's answer.
//
// The content-free `ss/` feed is deliberately not one: it reaches every device
// of the account without a subscription, so a copy on the carrier would
// duplicate every row to save one relay hop. Neither is the `s/` inventory,
// which drives the older whole-list recovery the hosted list does not use.
func mirroredStatusChannel(channel string) bool {
	rest, ok := strings.CutPrefix(channel, "s/")
	if !ok {
		return false
	}
	_, session, ok := strings.Cut(rest, "/")
	return ok && session != "" && session != domaincloud.InventorySessionID && !strings.Contains(session, "/")
}

// ChannelFull reports whether this error is one channel at its cap.
//
// The fairness reserve counts too: past 90% of the spool a loud recipient is
// held to a smaller allowance, and from the waiter's side that is the same
// fact — this channel may not have any more right now. What is deliberately
// **not** here is a line that is down, an envelope that would not seal or a
// sequence past the safe-integer domain: those are not "try again shortly".
func (r *Relay) ChannelFull(err error) bool {
	return errors.Is(err, adaptercloud.ErrSpoolCapacity) || errors.Is(err, adaptercloud.ErrSpoolFairness)
}

// ChannelByteLimit is what one wire channel may have owed to it, the
// register's `cloud.spool_channel_bytes`.
func (r *Relay) ChannelByteLimit() int {
	if r.Spool == nil {
		return int(capacity.Default(capacity.CloudSpoolChannelBytes))
	}
	return r.Spool.ChannelByteLimit()
}

func (r *Relay) keyID() string {
	if r.KeyID != "" {
		return r.KeyID
	}
	return domaincloud.MasterKeyID
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Relay) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log(format, args...)
	}
}
