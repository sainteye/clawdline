// Relay adapts cloudport.WireTransport and cloudport.Spool to Transport:
// inbound callbacks stay non-blocking (full queues route to a dedicated refusal
// lane) and every outbound sequence is sealed once on the spool.
package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// Relay is the Transport implementation backed by a live relay connection and spool.
type Relay struct {
	Transport    cloudport.WireTransport
	Spool        cloudport.Spool
	MachineID    string
	Signer       domaincloud.DeviceKey
	Secret       domaincloud.ContentKey
	KeyID        string
	Keys         *domaincloud.KeyEpoch // when set, holds content-key fence from reserve through mirror
	Now          func() time.Time
	Log          func(format string, args ...any)
	Depth        int
	Audience     func(sender string)
	Terminal     func(Inbound)
	Direct       func(viewer, channel string, class domaincloud.Class, payload []byte) error
	MirrorStatus func(channel string, sealed []byte)

	once     sync.Once
	requests chan Inbound
	refusals chan Inbound

	mu         sync.Mutex
	refused    int
	unanswered int
	lastAt     time.Time
}

const refusalLane = 16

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

// Refused returns the channel of overflow requests for Service to refuse.
func (r *Relay) Refused() <-chan Inbound { r.start(); return r.refusals }

// QueueDepth is the request queue capacity reported in busy refusals.
func (r *Relay) QueueDepth() int { r.start(); return cap(r.requests) }

// Unanswered counts a refused request whose sender could not be told.
func (r *Relay) Unanswered(in Inbound, why string) {
	r.mu.Lock()
	r.unanswered++
	r.lastAt = r.now()
	r.mu.Unlock()
	r.logf("cloud: a request from %s seq=%d was refused at a full queue and its sender could not be told: %s",
		in.Sender, in.Sequence, why)
}

// Close ends Service.Run.
func (r *Relay) Close() { r.start(); close(r.requests); close(r.refusals) }

// Refusals reports queue refusal and drop counts for Link.Status.
func (r *Relay) Refusals() (refused, unanswered int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refused, r.unanswered
}

// Queue reports the `cloud.relay_queue` capacity reading.
func (r *Relay) Queue() (waiting, depth int, counters capacity.Counters) {
	r.start()
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests), cap(r.requests), capacity.Counters{
		Refused: int64(r.refused), Dropped: int64(r.unanswered), LastActionAt: r.lastAt,
	}
}

// Publish seals one answer and queues it on the spool for ordered delivery.
func (r *Relay) Publish(ctx context.Context, out Outbound) error {
	_, err := r.PublishTracked(ctx, out)
	return err
}

// PublishTracked returns the envelope sequence so a terminal refusal can
// retire its relay registration only after that specific receipt is settled.
func (r *Relay) PublishTracked(ctx context.Context, out Outbound) (uint64, error) {
	if r.Transport == nil || r.Spool == nil {
		return 0, cloudport.ErrRelayNotReady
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
	// Direct-carrier answers use the carrier's own sequence and never enter the spool.
	if out.Direct {
		if r.Direct == nil || out.Reply.Sender == "" {
			return 0, cloudport.ErrNoDirectCarrier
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

	kind := strings.SplitN(out.Channel, "/", 2)[0]
	// Track the reservation phase under the handler's correlation; the drain
	// continues the same correlation on the spooled row.
	h := connectionhealth.StartCarried(ctx, connectionhealth.StageHandlerCompleted, connectionhealth.LocRelayReserve)
	queued := false
	defer func() { h.End(queued) }()
	var (
		seq uint64
		err error
	)
	// Only latest-value channels (`s/`, `orch/`) coalesce; `t/` answers and refusals never do.
	reserved := botreadtrace.Measure(ctx, "response_reserve")
	switch {
	case out.Refusal:
		seq, err = r.Spool.ReserveRefusal(kind, out.Channel, out.Channel, len(out.Payload))
	case r.Spool.IsLatestValue(kind):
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
	// Mirror per-session `s/<machine>/<session>` rows (excluding inventory and `ss/`) onto open carriers.
	if r.MirrorStatus != nil && mirroredStatusChannel(out.Channel) {
		r.MirrorStatus(out.Channel, sealed)
	}
	return seq, nil
}

func mirroredStatusChannel(channel string) bool {
	rest, ok := strings.CutPrefix(channel, "s/")
	if !ok {
		return false
	}
	_, session, ok := strings.Cut(rest, "/")
	return ok && session != "" && session != domaincloud.InventorySessionID && !strings.Contains(session, "/")
}

// ChannelFull reports whether err is a per-channel spool capacity or fairness refusal.
func (r *Relay) ChannelFull(err error) bool {
	return r.Spool != nil && r.Spool.IsChannelFull(err)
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
