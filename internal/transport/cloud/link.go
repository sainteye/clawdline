package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// LinkOptions is everything the wiring needs from the daemon.
type LinkOptions struct {
	ContentKeyRuntime     bool
	Dir                   string
	ForeignDirs           []string
	Handler               http.Handler
	Receipts              receipt.Store
	AdmitExecution        func(context.Context, string, string, string) error
	Sessions              func(context.Context) ([]byte, bool)
	SessionsFresh         func(context.Context) ([]byte, bool)
	PromptChanges         <-chan struct{}
	SessionLook           func(id string)
	TerminalService       func() (*terminals.Service, error)
	TerminalProject       func(context.Context, string) (string, bool)
	OpenSettings          cloudport.SettingsOpener
	OpenKeys              cloudport.KeyStoreOpener
	Backend               cloudport.LinkBackend
	OnContentEpoch        func(cloudport.RekeyHost) (rawRekey func([]byte) error, resume func(domaincloud.RevocationIntent) error, authorityMu *sync.Mutex)
	RawRekeyContext       func(ctx context.Context, raw []byte, send func([]byte) error) error
	IsFinalOpenFailure    func(error) bool
	RewireRetryDelay      func(failures int) time.Duration
	BotStopTimeout        time.Duration
	Authorize             func(*http.Request)
	Version               string
	APILevel              int
	Log                   func(format string, args ...any)
	Now                   func() time.Time
	QueueDepth            int
	ReadQueueDepth        int
	RefusalQueueDepth     int
	SpoolRows             int
	SpoolBytes            int
	SpoolChannelBytes     int
	SpoolReceipts         int
	Health                *connectionhealth.Tracker
	OnRefusal             func(status int, code, operation, layer, field string)
	OnTransportGeneration func(ctx context.Context, rawTransport any) <-chan struct{}
}

type linkGeneration struct {
	contentEpoch *domaincloud.KeyEpoch
	authorityMu  *sync.Mutex
	transport    cloudport.WireTransport
	relay        *Relay
	service      Service
	stopRekey    context.CancelFunc
	fingerprint  string
	peerGen      uint64
}

type linkLifecycle struct {
	state          string
	lastErr        string
	lastErrAt      time.Time
	lastKind       string
	openErr        error
	answered       int
	refused        int
	stopRun        context.CancelFunc
	running        bool
	retired        bool
	signingVersion uint64
	wiredVersion   uint64
	recovery       *linkGeneration
}

type linkIngress struct {
	peer     cloudport.PeerIngress
	publish  cloudport.PublishIngress
	terminal cloudport.TerminalIngress
}

func (g *linkIngress) peerOf(mu *sync.Mutex) cloudport.PeerIngress {
	mu.Lock()
	defer mu.Unlock()
	return g.peer
}

func (g *linkIngress) publishOf(mu *sync.Mutex) cloudport.PublishIngress {
	mu.Lock()
	defer mu.Unlock()
	return g.publish
}

func (g *linkIngress) terminalOf(mu *sync.Mutex) cloudport.TerminalIngress {
	mu.Lock()
	defer mu.Unlock()
	return g.terminal
}

// Link is one machine's Cloud line.
type Link struct {
	opts         LinkOptions
	readSettings cloudport.SettingsReader
	settings     cloudport.Settings
	identity     cloudport.Identity
	keys         cloudport.KeyStore
	pinned       cloudport.LinkPinnedStore
	roster       cloudport.Roster
	readLane     readLaneLimiter
	rosterReads  rosterCache

	rotateMu  sync.Mutex
	mu        sync.Mutex
	gen       linkGeneration
	lifecycle linkLifecycle
	ingress   linkIngress
}

const (
	CloudTerminalRosterRefreshLimit      = 15
	CloudRelayRosterRefreshLimit         = 30
	CloudTerminalRosterDeadlineLimit     = 2
	CloudTerminalRosterRetrySecondsLimit = 1
)

// TerminalVerdict is a Cloud viewer's terminal authority at one moment.
type TerminalVerdict int

const (
	TerminalUnverified TerminalVerdict = iota
	TerminalAllowed
	TerminalDenied
)

var errRosterReadWait = errors.New("the device roster read did not finish within its deadline")

// ErrDisabledLink is Run's answer for a link whose switch is off.
var ErrDisabledLink = errors.New("the cloud line is off in this app's settings")

// ErrLinkRetired is RotateSigningKey's answer when a daemon reload has already
// retired this Link instance in favor of a replacement.
var ErrLinkRetired = errors.New("this cloud link has been retired by a reload; retry on the current link")

// Open reads the settings and, when the switch is on, everything the line
// needs. It connects nothing; Run does that.
func Open(opts LinkOptions) (*Link, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.OpenSettings == nil {
		return nil, errors.New("cloud settings opener is not configured")
	}
	readSettings := opts.OpenSettings(opts.Dir, opts.ForeignDirs...)
	settings, err := readSettings()
	if err != nil {
		return nil, err
	}
	link := &Link{
		opts:         opts,
		readSettings: readSettings,
		settings:     settings,
		lifecycle:    linkLifecycle{state: StateOff},
	}
	if !settings.Enabled {
		return link, nil
	}
	if opts.OpenKeys == nil {
		return link.failOpen(errors.New("cloud key store opener is not configured")), nil
	}
	if cloudport.IsNilInterface(opts.Backend) {
		return link.failOpen(errors.New("cloud link backend is not configured")), nil
	}
	keys, err := opts.OpenKeys(opts.Dir, opts.ForeignDirs...)
	if err != nil {
		return link.failOpen(err), nil
	}
	if cloudport.IsNilInterface(keys) {
		return link.failOpen(errors.New("cloud key store is not configured")), nil
	}
	link.keys = keys
	identity, found, err := opts.Backend.LoadIdentity(keys.Dir())
	switch {
	case err != nil:
		return link.failOpen(err), nil
	case !found:
		return link.failOpen(cloudport.ErrNoIdentity), nil
	}
	if err := opts.Backend.CheckEnvironment(identity, settings); err != nil {
		return link.failOpen(err), nil
	}
	link.identity = identity
	if pinned := opts.Backend.OpenPinned(keys.Dir()); !cloudport.IsNilInterface(pinned) {
		link.pinned = pinned
	}
	if roster := opts.Backend.NewRoster(settings.APIBase, identity.MachineCredential, opts.Now); !cloudport.IsNilInterface(roster) {
		link.roster = roster
	}
	link.reconcilePendingDeviceKey(context.Background())
	if err := link.wire(); err != nil {
		return link.failOpen(err), nil
	}
	link.mu.Lock()
	link.lifecycle.state = cloudport.StateIdle
	link.mu.Unlock()
	return link, nil
}

func (l *Link) backend() cloudport.LinkBackend { return l.opts.Backend }

func (l *Link) currentGeneration() linkGeneration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gen
}

func (l *Link) accessPolicy() accessPolicy {
	return accessPolicy{
		enabledOnBoot: l.settings.Enabled,
		accountID:     l.identity.AccountID,
		readSettings:  l.readSettings,
		pinned:        l.pinned,
		roster:        l.roster,
		authenticatedKey: func(viewer string) ed25519.PublicKey {
			if t := l.ingress.terminalOf(&l.mu); t != nil {
				return t.AuthenticatedKey(viewer)
			}
			return nil
		},
		rosterFresh: func() error {
			return l.rosterReads.read(l.opts.Now, l.roster.Refresh, l.logf)
		},
		rosterFreshFor: func(ctx context.Context) error {
			maxAge := CloudTerminalRosterRefreshLimit * time.Second
			if viaCloudRelay(ctx) {
				maxAge = CloudRelayRosterRefreshLimit * time.Second
			}
			return l.rosterReads.readWithin(l.opts.Now, maxAge, l.roster.Refresh, l.logf)
		},
		logf: l.logf,
	}
}

// TerminalViewerAccess checks whether device may currently use Cloud terminals.
func (l *Link) TerminalViewerAccess(device string) error {
	return l.accessPolicy().terminalViewerAccess(device)
}

// TerminalViewerOperate rechecks operate scope and terminal authority before each effect.
func (l *Link) TerminalViewerOperate(device string) error {
	return l.accessPolicy().terminalViewerOperate(device)
}

// wire builds everything downstream of the keys: the spool, transport, relay,
// and service callbacks, publishing one consistent generation under l.mu.
// If another signing-key rotation finishes while wiring, wire rebuilds for the
// newest persisted signer before publishing l.gen.
func (l *Link) wire() error {
	backend := l.backend()
	if cloudport.IsNilInterface(backend) {
		return errors.New("cloud link backend is not configured")
	}
	for {
		l.mu.Lock()
		targetVer := l.lifecycle.signingVersion
		l.mu.Unlock()
		committed, err := l.wireOnce(backend, targetVer)
		if err != nil {
			return err
		}
		if committed {
			return nil
		}
	}
}

func (l *Link) wireContentKey(authorityMu *sync.Mutex) (domaincloud.ContentKey, string, *domaincloud.KeyEpoch, error) {
	if !l.opts.ContentKeyRuntime {
		secret, err := domaincloud.LoadOrCreateMasterSecret(l.keys, rand.Reader)
		return secret, domaincloud.MasterKeyID, nil, err
	}
	if authorityMu != nil {
		authorityMu.Lock()
		defer authorityMu.Unlock()
	}
	if epoch := l.currentGeneration().contentEpoch; epoch != nil {
		var secret domaincloud.ContentKey
		keyID := ""
		if state, err := epoch.Current(); err == nil {
			secret, keyID = state.Key, state.KeyID
		}
		return secret, keyID, epoch, nil
	}
	state, err := l.keys.LoadOrCreateContentKey(rand.Reader)
	if errors.Is(err, domaincloud.ErrContentKeyPending) {
		state, err = l.keys.RecoverContentKey()
	}
	if err != nil {
		return domaincloud.ContentKey{}, "", nil, err
	}
	epoch, err := domaincloud.NewKeyEpoch(state)
	if err != nil {
		return domaincloud.ContentKey{}, "", nil, err
	}
	return state.Key, state.KeyID, epoch, nil
}

func (l *Link) wireOnce(backend cloudport.LinkBackend, targetVer uint64) (bool, error) {
	keys, identity, settings, opts := l.keys, l.identity, l.settings, l.opts
	key, err := domaincloud.LoadOrCreateDeviceKey(keys, rand.Reader)
	if err != nil {
		return false, err
	}
	var (
		rawRekey         func([]byte) error
		resumeRevocation func(domaincloud.RevocationIntent) error
		authorityMu      *sync.Mutex
	)
	if opts.ContentKeyRuntime && opts.OnContentEpoch != nil {
		rawRekey, resumeRevocation, authorityMu = opts.OnContentEpoch(l.RekeyHost())
	}
	secret, keyID, epoch, err := l.wireContentKey(authorityMu)
	if err != nil {
		return false, err
	}

	spool, err := backend.NewSpool(keys.Dir(), identity.MachineID, cloudport.SpoolLimits{
		GlobalRowCap:     opts.SpoolRows,
		GlobalByteCap:    opts.SpoolBytes,
		RecipientByteCap: opts.SpoolChannelBytes,
		ReceiptCap:       opts.SpoolReceipts,
	}, opts.Now)
	if err != nil {
		return false, err
	}
	if cloudport.IsNilInterface(spool) {
		return false, errors.New("cloud spool is not configured")
	}
	status := backend.NewStatusRecorder(opts.Now(), identity, settings.RelayURL)
	relay := &Relay{
		Spool:     spool,
		MachineID: identity.MachineID,
		Signer:    key,
		Secret:    secret,
		KeyID:     keyID,
		Keys:      epoch,
		Now:       opts.Now,
		Log:       opts.Log,
		Depth:     opts.QueueDepth,
	}
	boundRekey, bindTr, stopRekey := l.wrapGenerationRekey(rawRekey)
	transport, err := backend.NewTransport(cloudport.TransportOptions{
		RelayURL:      settings.RelayURL,
		APIBase:       settings.APIBase,
		Identity:      identity,
		Signer:        key,
		Spool:         spool,
		Status:        status,
		Replay:        domaincloud.NewReplayWindow(0),
		Inbound:       relay.Deliver,
		DirectInbound: relay.DeliverDirect,
		InboundTraced: relay.DeliverTraced,
		PeerFrame: func(frame []byte) {
			if p := l.ingress.peerOf(&l.mu); p != nil {
				p.Enqueue(frame)
			}
		},
		PeerAck: func(frame []byte) {
			if p := l.ingress.peerOf(&l.mu); p != nil {
				p.EnqueueAck(frame)
			}
		},
		OnDisconnect: func() {
			if t := l.ingress.terminalOf(&l.mu); t != nil {
				t.OnDisconnect()
			}
		},
		TerminalConnectionGone: func(viewer, connection string) {
			if t := l.ingress.terminalOf(&l.mu); t != nil {
				t.ConnectionGone(viewer, connection)
			}
		},
		OnSettled: func(channel string, seq uint64, kind cloudport.SettleKind) {
			if t := l.ingress.terminalOf(&l.mu); t != nil {
				t.ReceiptSettled(channel, seq, kind)
			}
		},
		OnAck: func(frame cloudport.AckFrame) {
			if frame.Status != cloudport.AckDelivered {
				return
			}
			if pub := l.ingress.publishOf(&l.mu); pub != nil {
				pub.Acked(frame.Ch, frame.Fanout)
				if mirroredStatusChannel(frame.Ch) {
					pub.RichRowAcked(frame.Ch, frame.Seq, frame.Fanout)
				}
			}
		},
		PublicKeyFor:  func(sender string) (ed25519.PublicKey, bool) { return l.accessPolicy().publicKeyFor(sender) },
		ContentKey:    secret,
		KeyEpoch:      epoch,
		RawRekeyOffer: boundRekey,
		Log:           func(line string) { l.logf("%s", line) },
		Now:           opts.Now,
		Health:        opts.Health,
	})
	if err != nil {
		stopRekey()
		return false, err
	}
	if cloudport.IsNilInterface(transport) {
		stopRekey()
		return false, errors.New("cloud transport is not configured")
	}
	bindTr(transport)
	relay.Transport = transport
	candidate := linkGeneration{
		contentEpoch: epoch,
		authorityMu:  authorityMu,
		transport:    transport,
		relay:        relay,
		service:      buildRelayAndService(l, relay),
		stopRekey:    stopRekey,
		fingerprint:  key.Fingerprint(),
	}
	committed, err := l.commitGeneration(candidate, targetVer, resumeRevocation)
	if err != nil || !committed {
		stopRekey()
	}
	return committed, err
}

func (l *Link) commitGeneration(candidate linkGeneration, targetVer uint64, resumeRevocation func(domaincloud.RevocationIntent) error) (bool, error) {
	if candidate.authorityMu != nil {
		candidate.authorityMu.Lock()
		defer candidate.authorityMu.Unlock()
	}
	if candidate.contentEpoch != nil && resumeRevocation != nil {
		if r, pending, err := l.keys.PendingRevocation(); err != nil {
			return false, err
		} else if pending {
			l.mu.Lock()
			l.lifecycle.recovery = &candidate
			l.mu.Unlock()
			err = resumeRevocation(r)
			l.mu.Lock()
			l.lifecycle.recovery = nil
			l.mu.Unlock()
			if err != nil {
				return false, err
			}
		}
	}
	l.mu.Lock()
	if l.lifecycle.signingVersion != targetVer {
		l.mu.Unlock()
		return false, nil
	}
	prevStopRekey := l.gen.stopRekey
	candidate.peerGen = l.gen.peerGen + 1
	l.gen = candidate
	l.lifecycle.wiredVersion = targetVer
	l.mu.Unlock()
	if prevStopRekey != nil {
		prevStopRekey()
	}
	return true, nil
}

func buildRelayAndService(l *Link, relay *Relay) Service {
	opts, identity, settings := l.opts, l.identity, l.settings
	relay.Audience = func(sender string) {
		if pub := l.ingress.publishOf(&l.mu); pub != nil {
			pub.Seen(sender)
		}
	}
	relay.Terminal = func(in Inbound) {
		if t := l.ingress.terminalOf(&l.mu); t != nil {
			t.Deliver(cloudport.TerminalInbound{
				Channel: in.Channel, Class: in.Class, Sender: in.Sender,
				Sequence: in.Sequence, VerifiedKey: in.VerifiedKey, Plaintext: in.Plaintext,
			})
		}
	}
	relay.Direct = func(viewer, channel string, class domaincloud.Class, payload []byte) error {
		if t := l.ingress.terminalOf(&l.mu); t != nil {
			return t.SendCarrierEnvelope(viewer, channel, class, payload)
		}
		return cloudport.ErrNoDirectCarrier
	}
	relay.MirrorStatus = func(channel string, sealed []byte) {
		if t := l.ingress.terminalOf(&l.mu); t != nil {
			t.MirrorStatusRow(channel, sealed)
		}
	}
	starting := func() (cloudops.SessionsStated, *cloudops.Refusal) {
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_starting",
			Message: "This machine has not started publishing its Sessions yet; try again shortly."}
	}
	return Service{
		MachineID: identity.MachineID,
		Bridge: cloudops.Bridge{
			MachineID:              identity.MachineID,
			Receipts:               opts.Receipts,
			EnforceSessionReceipts: true,
			AdmitExecution:         opts.AdmitExecution,
			Router: Router{
				Handler:   opts.Handler,
				Authorize: opts.Authorize,
				AppOrigin: settings.AppOrigin,
				ViewerGrant: func(ctx context.Context, account, sender string, key ed25519.PublicKey) (cloudport.AssistantViewerGrant, error) {
					return l.accessPolicy().viewerGrant(ctx, account, sender, key)
				},
			},
			AllowCommands: func() bool { return l.accessPolicy().allowCommands() },
			Authority: func(ctx context.Context, sender string, key ed25519.PublicKey, requiresWriteGate bool) cloudops.Authority {
				return l.accessPolicy().authority(ctx, sender, key, requiresWriteGate)
			},
			TranscriptAuthority: func(ctx context.Context, sender string, key ed25519.PublicKey) cloudops.Authority {
				return l.accessPolicy().transcriptAuthority(ctx, sender, key)
			},
			ViewerEvents: &cloudops.ViewerEventLog{Log: l.logf, Now: opts.Now},
			Sessions: func(ctx context.Context) (cloudops.SessionsStated, *cloudops.Refusal) {
				if pub := l.ingress.publishOf(&l.mu); pub != nil {
					return pub.Snapshot(ctx)
				}
				return starting()
			},
			SessionsFor: func(ctx context.Context, sender string, first bool) (cloudops.SessionsStated, *cloudops.Refusal) {
				if pub := l.ingress.publishOf(&l.mu); pub != nil {
					return pub.SnapshotFrom(ctx, sender, first)
				}
				return starting()
			},
			SessionRow: func(ctx context.Context, sender, id string) (cloudops.SessionsStated, *cloudops.Refusal) {
				if pub := l.ingress.publishOf(&l.mu); pub != nil {
					return pub.StateRow(ctx, sender, id)
				}
				return starting()
			},
		},
		Transport: relay,
		Log:       opts.Log,
		OnRefusal: opts.OnRefusal,
		Acted: func() {
			if pub := l.ingress.publishOf(&l.mu); pub != nil {
				pub.Settle()
			}
		},
	}
}

// Enabled reports whether the link's switch is on.
func (l *Link) Enabled() bool { return l.settings.Enabled }

// MachineCredentials returns this machine's enrolled identity and API base when
// Cloud is enabled and enrolled, for daemon-side control-plane adapters only.
// The machine credential must stay captured by those adapters and never be
// exposed to HTTP handlers, status JSON, or logs.
func (l *Link) MachineCredentials() (cloudport.Identity, bool) {
	if l == nil || !l.settings.Enabled || !l.identity.Valid() || l.settings.APIBase == "" {
		return cloudport.Identity{}, false
	}
	return linkPortIdentity(l.identity, l.settings), true
}

// Run opens the line and answers requests until ctx is cancelled.
func (l *Link) Run(ctx context.Context) error {
	if !l.settings.Enabled {
		return ErrDisabledLink
	}
	defer func() {
		if t := l.ingress.terminalOf(&l.mu); t != nil {
			t.CloseMux()
		}
	}()
	l.mu.Lock()
	if l.gen.transport == nil && l.lifecycle.wiredVersion == l.lifecycle.signingVersion {
		msg := l.lifecycle.lastErr
		l.mu.Unlock()
		if msg == "" {
			msg = "no reason was recorded"
		}
		return errors.New("the cloud line could not be opened: " + msg)
	}
	l.lifecycle.running = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.lifecycle.running = false
		l.lifecycle.stopRun = nil
		l.mu.Unlock()
	}()
	rewireFailures := 0
	for {
		l.mu.Lock()
		needsWire := l.lifecycle.wiredVersion != l.lifecycle.signingVersion || l.gen.transport == nil
		l.mu.Unlock()
		if needsWire {
			if err := l.wire(); err != nil {
				l.fail(err)
				if errors.Is(err, cloudport.ErrNoIdentity) || (l.opts.IsFinalOpenFailure != nil && l.opts.IsFinalOpenFailure(err)) {
					return err
				}
				rewireFailures++
				if !l.waitRewireBackoff(ctx, rewireFailures, err) {
					return ctx.Err()
				}
				continue
			}
			rewireFailures = 0
			l.logf("cloud: the line is coming back on the rotated key %s", l.Fingerprint())
		}
		runCtx, stop := context.WithCancel(ctx)
		l.mu.Lock()
		if l.lifecycle.wiredVersion != l.lifecycle.signingVersion {
			l.mu.Unlock()
			stop()
			continue
		}
		l.lifecycle.stopRun = stop
		l.mu.Unlock()

		err := l.runOnce(runCtx)
		stop()

		l.mu.Lock()
		l.lifecycle.stopRun = nil
		needsRewire := l.lifecycle.wiredVersion != l.lifecycle.signingVersion
		l.mu.Unlock()

		if !needsRewire || ctx.Err() != nil {
			return err
		}
	}
}

func (l *Link) runOnce(ctx context.Context) error {
	gen := l.currentGeneration()
	if gen.transport == nil || gen.relay == nil {
		return errors.New("cloud link generation is not wired")
	}
	if gen.stopRekey != nil {
		defer gen.stopRekey()
	}
	if peer := l.ingress.peerOf(&l.mu); peer != nil {
		peerCtx, stopPeer := context.WithCancel(ctx)
		waitPeer := peer.Start(peerCtx)
		defer func() { stopPeer(); waitPeer() }()
	}
	if term := l.ingress.terminalOf(&l.mu); term != nil {
		termCtx, stopTerm := context.WithCancel(ctx)
		waitTerm := term.Start(termCtx)
		defer func() { stopTerm(); waitTerm() }()
	}
	if l.opts.OnTransportGeneration != nil {
		botCtx, stopBot := context.WithCancel(ctx)
		botDone := l.opts.OnTransportGeneration(botCtx, gen.transport.Raw())
		defer func() { stopBot(); l.waitBotWorkerStop(botDone) }()
	}
	if err := l.roster.Refresh(ctx); err != nil {
		l.logf("cloud: the device roster could not be read: %v", err)
		l.fail(err)
	}

	answers := make(chan struct{})
	go func() {
		defer close(answers)
		_ = l.runServiceGeneration(ctx, gen)
	}()
	go func() {
		ticker := time.NewTicker(cloudport.RosterRefresh)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := l.roster.Refresh(ctx); err != nil {
					l.logf("cloud: the device roster could not be read: %v", err)
				}
			}
		}
	}()
	stopPub := startPublishGeneration(ctx, l, gen.transport)
	defer stopPub()

	err := gen.transport.Run(ctx)
	gen.relay.Close()
	<-answers
	if err != nil && !errors.Is(err, context.Canceled) {
		l.fail(err)
	}
	return err
}

func (l *Link) runService(ctx context.Context) error {
	return l.runServiceGeneration(ctx, l.currentGeneration())
}

func (l *Link) runServiceGeneration(ctx context.Context, gen linkGeneration) error {
	return newLinkIngressSchedulerFor(l, gen).run(ctx)
}

func (l *Link) ReadLaneReadings() (active, waiting capacity.Reading) {
	return l.readLane.readings()
}

func (l *Link) BotFollowReading() capacity.Reading   { return l.readLane.followReading() }
func (l *Link) LaneRefusalReading() capacity.Reading { return l.readLane.refusalReading() }

func (l *Link) RelayQueue() (waiting, depth int, counters capacity.Counters, ok bool) {
	relay := l.currentGeneration().relay
	if relay == nil {
		return 0, 0, capacity.Counters{}, false
	}
	waiting, depth, counters = relay.Queue()
	return waiting, depth, counters, true
}

func (l *Link) SpoolReadings() (rows, bytes capacity.Reading, ok bool) {
	if s := linkSpool(l); s != nil {
		rows, bytes = s.Readings()
		return rows, bytes, true
	}
	return capacity.Reading{}, capacity.Reading{}, false
}

func (l *Link) SpoolChannelReadings() (channelBytes, receipts capacity.Reading, ok bool) {
	if s := linkSpool(l); s != nil {
		channelBytes, receipts = s.ChannelReadings()
		return channelBytes, receipts, true
	}
	return capacity.Reading{}, capacity.Reading{}, false
}

func (l *Link) SpoolRefusalReading() (capacity.Reading, bool) {
	if s := linkSpool(l); s != nil {
		return s.RefusalReading(), true
	}
	return capacity.Reading{}, false
}

func linkSpool(l *Link) cloudport.Spool {
	if r := l.currentGeneration().relay; r != nil {
		return r.Spool
	}
	return nil
}

func (l *Link) fail(err error) {
	if err == nil {
		return
	}
	var text, kind string
	if backend := l.backend(); !cloudport.IsNilInterface(backend) {
		f := backend.DescribeFailure(err)
		text, kind = f.Message, f.Kind
	}
	if text == "" {
		text = err.Error()
	}
	l.mu.Lock()
	l.lifecycle.lastErr, l.lifecycle.lastErrAt, l.lifecycle.lastKind = text, l.opts.Now(), kind
	l.mu.Unlock()
}

func (l *Link) failOpen(err error) *Link {
	l.fail(err)
	l.mu.Lock()
	l.lifecycle.openErr = err
	l.mu.Unlock()
	return l
}

// OpenFailure returns why Open could not finish an enabled line, or nil.
func (l *Link) OpenFailure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lifecycle.openErr
}

// Fingerprint is this machine's signing key, as a person reads it aloud.
func (l *Link) Fingerprint() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gen.fingerprint
}

func (l *Link) logf(format string, args ...any) {
	if l.opts.Log != nil {
		l.opts.Log(format, args...)
	}
}
