package cloudwiring

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/botroutinehooks"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// DefaultLinkBackend returns the adaptercloud-backed LinkBackend for production
// daemons and integration tests.
func DefaultLinkBackend() cloudport.LinkBackend { return adapterLinkBackend{} }

// OpenRefusedForGood reports whether a failed Open is an authoritative answer
// that retrying cannot change.
func OpenRefusedForGood(err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, cloudport.ErrNoIdentity),
		errors.Is(err, adaptercloud.ErrNoIdentity),
		errors.Is(err, adaptercloud.ErrOtherEnvironment),
		errors.Is(err, adaptercloud.ErrLoginDenied),
		adaptercloud.IsTerminalAuthorization(err):
		return true
	}
	return false
}

// ScheduleWebhooks builds the machine-authenticated schedule webhook client for
// link when it is enabled and enrolled.
func ScheduleWebhooks(link *cloudtransport.Link) (schedulewebhook.Identity, schedulewebhook.Cloud, bool) {
	id, ok := link.MachineCredentials()
	if !ok {
		return schedulewebhook.Identity{}, nil, false
	}
	return schedulewebhook.Identity{AccountID: id.AccountID, MachineID: id.MachineID},
		adaptercloud.NewScheduleWebhookClient(id.APIBase, id.MachineCredential), true
}

// BotRoutineHooks builds the Bot routine hooks client for link when it is
// enabled and enrolled.
func BotRoutineHooks(link *cloudtransport.Link) (botroutinehooks.Identity, botroutinehooks.Cloud, bool) {
	id, ok := link.MachineCredentials()
	if !ok {
		return botroutinehooks.Identity{}, nil, false
	}
	return botroutinehooks.Identity{AccountID: id.AccountID, MachineID: id.MachineID},
		adaptercloud.NewBotRoutineHookClient(id.APIBase, id.MachineCredential), true
}

// BindBotNetwork adapts a Bot network worker starter to LinkOptions.OnTransportGeneration
// so signing-key rotations stop the previous Bot rail and assistant sources before
// attaching them to the replacement transport generation.
func BindBotNetwork(start func(context.Context, *adaptercloud.Transport) <-chan struct{}) func(context.Context, any) <-chan struct{} {
	if start == nil {
		return nil
	}
	return func(ctx context.Context, raw any) <-chan struct{} {
		tr, _ := raw.(*adaptercloud.Transport)
		return start(ctx, tr)
	}
}

// PushClientFor builds an adaptercloud.PushClient from any registered Cloud
// line exposing MachineCredentials.
func PushClientFor(line any) (adaptercloud.PushClient, bool) {
	if cloudport.IsNilInterface(line) {
		return adaptercloud.PushClient{}, false
	}
	creds, ok := line.(interface {
		MachineCredentials() (cloudport.Identity, bool)
	})
	if !ok {
		return adaptercloud.PushClient{}, false
	}
	id, ok := creds.MachineCredentials()
	if !ok {
		return adaptercloud.PushClient{}, false
	}
	return adaptercloud.NewPushClient(id.APIBase, id.MachineCredential), true
}

type adapterLinkBackend struct{}

func (adapterLinkBackend) LoadIdentity(keysDir string) (cloudport.Identity, bool, error) {
	id, found, err := adaptercloud.NewIdentityStore(keysDir).Load()
	return cloudport.Identity{
		AccountID: id.AccountID, MachineID: id.MachineID,
		MachineCredential: id.MachineCredential, Name: id.Name, APIBase: id.APIBase,
	}, found, err
}

func (adapterLinkBackend) CheckEnvironment(id cloudport.Identity, s cloudport.Settings) error {
	return adaptercloud.CheckEnvironment(
		adaptercloud.Identity{
			AccountID: id.AccountID, MachineID: id.MachineID,
			MachineCredential: id.MachineCredential, Name: id.Name, APIBase: id.APIBase,
		},
		adaptercloud.Settings{APIBase: s.APIBase, RelayURL: s.RelayURL, AppOrigin: s.AppOrigin},
	)
}

func (adapterLinkBackend) OpenPinned(keysDir string) cloudport.LinkPinnedStore {
	return WrapPinnedStore(adaptercloud.NewPinnedStore(keysDir))
}

func (adapterLinkBackend) NewSpool(keysDir, machineID string, overrides cloudport.SpoolLimits, now func() time.Time) (cloudport.Spool, error) {
	fence := adaptercloud.NewFileFence(keysDir, machineID)
	limits := adaptercloud.DefaultSpoolLimits()
	if overrides.GlobalRowCap > 0 && overrides.GlobalRowCap < limits.GlobalRowCap {
		limits.GlobalRowCap = overrides.GlobalRowCap
	}
	if overrides.GlobalByteCap > 0 && overrides.GlobalByteCap < limits.GlobalByteCap {
		limits.GlobalByteCap = overrides.GlobalByteCap
	}
	if overrides.RecipientByteCap > 0 && overrides.RecipientByteCap < limits.RecipientByteCap {
		limits.RecipientByteCap = overrides.RecipientByteCap
	}
	if overrides.ReceiptCap > 0 && overrides.ReceiptCap < limits.ReceiptCap {
		limits.ReceiptCap = overrides.ReceiptCap
	}
	spool, err := adaptercloud.NewSpool(limits, fence, now)
	if err != nil {
		return nil, err
	}
	return WrapSpool(spool), nil
}

func (adapterLinkBackend) NewStatusRecorder(now time.Time, id cloudport.Identity, relayURL string) cloudport.StatusRecorder {
	rec := adaptercloud.NewStatusRecorder(now)
	rec.SetEnabled(true)
	rec.SetIdentity(id.AccountID, id.MachineID, relayURL)
	return adapterStatusRecorder{rec: rec}
}

func (adapterLinkBackend) NewRoster(apiBase, credential string, now func() time.Time) cloudport.Roster {
	return WrapRoster(adaptercloud.NewRoster(apiBase, credential, now))
}

func (adapterLinkBackend) NewTransport(opts cloudport.TransportOptions) (cloudport.WireTransport, error) {
	adapterOpts, err := buildAdapterTransportOptions(opts)
	if err != nil {
		return nil, err
	}
	tr, err := adaptercloud.New(adapterOpts)
	if err != nil {
		return nil, err
	}
	return WrapTransport(tr), nil
}

func buildAdapterTransportOptions(opts cloudport.TransportOptions) (adaptercloud.Options, error) {
	var spool *adaptercloud.Spool
	if opts.Spool != nil {
		if cloudport.IsNilInterface(opts.Spool) {
			return adaptercloud.Options{}, fmt.Errorf("cloudwiring: spool %T is nil", opts.Spool)
		}
		w, ok := opts.Spool.(interface{ RawSpool() *adaptercloud.Spool })
		if !ok || w.RawSpool() == nil {
			return adaptercloud.Options{}, fmt.Errorf("cloudwiring: spool %T is not adapter-backed", opts.Spool)
		}
		spool = w.RawSpool()
	}
	var status *adaptercloud.StatusRecorder
	if opts.Status != nil {
		if cloudport.IsNilInterface(opts.Status) {
			return adaptercloud.Options{}, fmt.Errorf("cloudwiring: status recorder %T is nil", opts.Status)
		}
		rec, ok := opts.Status.RawStatusRecorder().(*adaptercloud.StatusRecorder)
		if !ok || rec == nil {
			return adaptercloud.Options{}, fmt.Errorf("cloudwiring: status recorder %T is not adapter-backed", opts.Status)
		}
		status = rec
	}
	return adaptercloud.Options{
		RelayURL: opts.RelayURL,
		Role:     "machine",
		Token: &adaptercloud.TokenSource{
			Client:     adaptercloud.NewAccountClient(opts.APIBase),
			Credential: opts.Identity.MachineCredential,
		},
		Identity: adaptercloud.Identity{
			AccountID: opts.Identity.AccountID, MachineID: opts.Identity.MachineID,
			MachineCredential: opts.Identity.MachineCredential, Name: opts.Identity.Name, APIBase: opts.Identity.APIBase,
		},
		Signer:                 opts.Signer,
		Spool:                  spool,
		Status:                 status,
		Replay:                 opts.Replay,
		Inbound:                opts.Inbound,
		DirectInbound:          opts.DirectInbound,
		InboundTraced:          opts.InboundTraced,
		PeerInbound:            opts.PeerFrame,
		PeerAck:                opts.PeerAck,
		PeerTaskStartInbound:   opts.PeerFrame,
		PeerTaskStartAck:       opts.PeerAck,
		PeerTaskProbeInbound:   opts.PeerFrame,
		PeerTaskProbeAck:       opts.PeerAck,
		PeerTaskEventInbound:   opts.PeerFrame,
		PeerDiscoveryInbound:   opts.PeerFrame,
		PeerDiscoveryStatus:    opts.PeerAck,
		PeerTaskEventAck:       opts.PeerAck,
		OnDisconnect:           opts.OnDisconnect,
		TerminalConnectionGone: opts.TerminalConnectionGone,
		OnSettled: func(channel string, seq uint64, kind adaptercloud.SettleKind) {
			if opts.OnSettled != nil {
				opts.OnSettled(channel, seq, cloudport.SettleKind(kind))
			}
		},
		OnAck: func(frame adaptercloud.AckFrame) {
			if opts.OnAck != nil {
				opts.OnAck(cloudport.AckFrame{
					Type: frame.Type, Ch: frame.Ch, Seq: frame.Seq, Fanout: frame.Fanout, Status: frame.Status,
				})
			}
		},
		PublicKeyFor:  opts.PublicKeyFor,
		ContentKey:    opts.ContentKey,
		KeyEpoch:      opts.KeyEpoch,
		RawRekeyOffer: opts.RawRekeyOffer,
		Log:           opts.Log,
		Now:           opts.Now,
		Health:        opts.Health,
	}, nil
}

func (adapterLinkBackend) CurrentMachineKey(ctx context.Context, apiBase, credential, machineID string) (string, int, error) {
	client := adaptercloud.NewAccountClient(apiBase)
	machines, err := client.Machines(ctx, credential)
	if err != nil {
		return "", 0, err
	}
	for _, machine := range machines {
		if machine.ID == machineID {
			return machine.KeyFingerprint, machine.KeyEpoch, nil
		}
	}
	return "", 0, fmt.Errorf("the control plane does not list %s", machineID)
}

func (adapterLinkBackend) RotateMachineKey(ctx context.Context, apiBase, credential, machineID string, pub ed25519.PublicKey, fingerprint string) (cloudport.RotatedMachineKey, error) {
	client := adaptercloud.NewAccountClient(apiBase)
	machines, err := client.Machines(ctx, credential)
	if err != nil {
		return cloudport.RotatedMachineKey{}, err
	}
	epoch := 0
	for _, machine := range machines {
		if machine.ID == machineID {
			epoch = machine.KeyEpoch
		}
	}
	if epoch < 1 {
		return cloudport.RotatedMachineKey{}, fmt.Errorf(
			"the control plane does not list %s, so there is no key epoch to rotate from", machineID)
	}
	rotated, err := client.RotateMachineKey(ctx, credential, machineID, pub, fingerprint, epoch)
	if err != nil {
		return cloudport.RotatedMachineKey{}, err
	}
	return cloudport.RotatedMachineKey{KeyEpoch: rotated.KeyEpoch, IdentityEpoch: rotated.IdentityEpoch}, nil
}

func (adapterLinkBackend) DescribeFailure(err error) cloudport.FailureDescription {
	if errors.Is(err, cloudport.ErrNoIdentity) {
		err = adaptercloud.ErrNoIdentity
	}
	f := adaptercloud.DescribeFailure(err)
	return cloudport.FailureDescription{Kind: string(f.Kind), Message: f.String()}
}

func (adapterLinkBackend) PeerFrameBytesLimit() int { return adaptercloud.PeerFrameBytesLimit }

// WrapPinnedStore adapts *adaptercloud.PinnedStore to cloudport.LinkPinnedStore.
func WrapPinnedStore(s *adaptercloud.PinnedStore) cloudport.LinkPinnedStore {
	if s == nil {
		return nil
	}
	return adapterPinnedStore{PinnedStore: s}
}

type adapterPinnedStore struct{ *adaptercloud.PinnedStore }

func (a adapterPinnedStore) VerifiedProjectAssistantGrant(expectedAccountID, verifiedSender string, verifiedKey ed25519.PublicKey) (cloudport.AssistantViewerGrant, error) {
	g, err := a.PinnedStore.VerifiedProjectAssistantGrant(expectedAccountID, verifiedSender, verifiedKey)
	if err != nil {
		return cloudport.AssistantViewerGrant{}, err
	}
	return cloudport.AssistantViewerGrant{
		PrincipalID: g.PrincipalID, ReaderID: g.ReaderID,
		AuthorizationRevision: g.AuthorizationRevision, Writable: g.Writable, Invited: g.Invited,
	}, nil
}

// WrapRoster adapts *adaptercloud.Roster to cloudport.Roster.
func WrapRoster(r *adaptercloud.Roster) cloudport.Roster {
	if r == nil {
		return nil
	}
	return adapterRoster{Roster: r}
}

type adapterRoster struct{ *adaptercloud.Roster }

func (a adapterRoster) Devices() []cloudport.RosterEntry {
	rows := a.Roster.Devices()
	out := make([]cloudport.RosterEntry, len(rows))
	for i, d := range rows {
		out[i] = cloudport.RosterEntry{
			ID: d.ID, Kind: d.Kind, Name: d.Name, Caps: d.Caps,
			PublicKey: d.PublicKey, Fingerprint: d.Fingerprint, RevokedAt: d.RevokedAt,
		}
	}
	return out
}

// WrapSpool adapts *adaptercloud.Spool to cloudport.Spool.
func WrapSpool(s *adaptercloud.Spool) cloudport.Spool {
	if s == nil {
		return nil
	}
	return adapterSpool{Spool: s}
}

type adapterSpool struct{ *adaptercloud.Spool }

func (a adapterSpool) RawSpool() *adaptercloud.Spool { return a.Spool }

func (a adapterSpool) ReserveRefusal(channel, recipient, logicalID string, bytes int) (uint64, error) {
	return a.Spool.ReserveRefusal(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes)
}

func (a adapterSpool) ReserveLatestValue(channel, recipient, logicalID string, bytes int) (uint64, error) {
	return a.Spool.ReserveLatestValue(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes)
}

func (a adapterSpool) ReserveAnswer(channel, recipient, logicalID string, bytes int, headroom bool) (uint64, error) {
	return a.Spool.ReserveAnswer(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes, headroom)
}

func (a adapterSpool) IsChannelFull(err error) bool {
	return errors.Is(err, adaptercloud.ErrSpoolCapacity) || errors.Is(err, adaptercloud.ErrSpoolFairness)
}

func (a adapterSpool) IsLatestValue(channel string) bool {
	return adaptercloud.SpoolChannel(channel).IsLatestValue()
}

func (a adapterSpool) Readings() (rows, bytes capacity.Reading) {
	return a.Spool.Readings()
}

func (a adapterSpool) ChannelReadings() (channelBytes, receipts capacity.Reading) {
	return a.Spool.ChannelReadings()
}

// WrapTransport adapts *adaptercloud.Transport to cloudport.WireTransport.
func WrapTransport(tr *adaptercloud.Transport) cloudport.WireTransport {
	if tr == nil {
		return nil
	}
	return adapterWireTransport{Transport: tr}
}

type adapterWireTransport struct{ *adaptercloud.Transport }

func (a adapterWireTransport) Raw() any { return a.Transport }

func (a adapterWireTransport) Status() cloudport.TransportStatus {
	s := a.Transport.Status()
	return cloudport.TransportStatus{
		LastClose: s.LastClose, LastCloseKind: string(adaptercloud.KindOfCode(s.LastClose)),
		Connects: s.Connects, Reconnects: s.Reconnects,
		Published: s.Published, Acked: s.Acked, PublishErrors: s.PublishErrors,
		InboundTotal: s.InboundTotal, InboundDropped: s.InboundDropped,
		ConnectedSince: s.ConnectedSince, TokenExpiresAt: s.TokenExpiresAt,
	}
}

type adapterStatusRecorder struct{ rec *adaptercloud.StatusRecorder }

func (a adapterStatusRecorder) RawStatusRecorder() any { return a.rec }
