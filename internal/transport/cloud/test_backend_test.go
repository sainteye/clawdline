package cloud

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type testLinkBackend struct{}

func (testLinkBackend) LoadIdentity(keysDir string) (cloudport.Identity, bool, error) {
	id, found, err := adaptercloud.NewIdentityStore(keysDir).Load()
	return cloudport.Identity{
		AccountID: id.AccountID, MachineID: id.MachineID,
		MachineCredential: id.MachineCredential, Name: id.Name, APIBase: id.APIBase,
	}, found, err
}

func (testLinkBackend) CheckEnvironment(id cloudport.Identity, s cloudport.Settings) error {
	return adaptercloud.CheckEnvironment(
		adaptercloud.Identity{
			AccountID: id.AccountID, MachineID: id.MachineID,
			MachineCredential: id.MachineCredential, Name: id.Name, APIBase: id.APIBase,
		},
		adaptercloud.Settings{APIBase: s.APIBase, RelayURL: s.RelayURL, AppOrigin: s.AppOrigin},
	)
}

func (testLinkBackend) OpenPinned(keysDir string) cloudport.LinkPinnedStore {
	return wrapTestPinned(adaptercloud.NewPinnedStore(keysDir))
}

func (testLinkBackend) NewSpool(keysDir, machineID string, overrides cloudport.SpoolLimits, now func() time.Time) (cloudport.Spool, error) {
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
	s, err := adaptercloud.NewSpool(limits, fence, now)
	if err != nil {
		return nil, err
	}
	return wrapTestSpool(s), nil
}

func (testLinkBackend) NewStatusRecorder(now time.Time, id cloudport.Identity, relayURL string) cloudport.StatusRecorder {
	rec := adaptercloud.NewStatusRecorder(now)
	rec.SetEnabled(true)
	rec.SetIdentity(id.AccountID, id.MachineID, relayURL)
	return testStatusRecorder{rec: rec}
}

func (testLinkBackend) NewRoster(apiBase, credential string, now func() time.Time) cloudport.Roster {
	return wrapTestRoster(adaptercloud.NewRoster(apiBase, credential, now))
}

func (testLinkBackend) NewTransport(opts cloudport.TransportOptions) (cloudport.WireTransport, error) {
	var spool *adaptercloud.Spool
	if w, ok := opts.Spool.(testSpool); ok {
		spool = w.Spool
	}
	var status *adaptercloud.StatusRecorder
	if opts.Status != nil {
		status, _ = opts.Status.RawStatusRecorder().(*adaptercloud.StatusRecorder)
	}
	tr, err := adaptercloud.New(adaptercloud.Options{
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
	})
	if err != nil {
		return nil, err
	}
	return wrapTestTransport(tr), nil
}

func (testLinkBackend) RotateMachineKey(ctx context.Context, apiBase, credential, machineID string, pub ed25519.PublicKey, fingerprint string) (cloudport.RotatedMachineKey, error) {
	client := adaptercloud.NewAccountClient(apiBase)
	machines, err := client.Machines(ctx, credential)
	if err != nil {
		return cloudport.RotatedMachineKey{}, err
	}
	epoch := 0
	for _, m := range machines {
		if m.ID == machineID {
			epoch = m.KeyEpoch
		}
	}
	if epoch < 1 {
		return cloudport.RotatedMachineKey{}, fmt.Errorf(
			"the control plane does not list %s, so there is no key epoch to rotate from", machineID)
	}
	rot, err := client.RotateMachineKey(ctx, credential, machineID, pub, fingerprint, epoch)
	if err != nil {
		return cloudport.RotatedMachineKey{}, err
	}
	return cloudport.RotatedMachineKey{KeyEpoch: rot.KeyEpoch, IdentityEpoch: rot.IdentityEpoch}, nil
}

func (testLinkBackend) DescribeFailure(err error) cloudport.FailureDescription {
	if errors.Is(err, cloudport.ErrNoIdentity) {
		err = adaptercloud.ErrNoIdentity
	}
	f := adaptercloud.DescribeFailure(err)
	return cloudport.FailureDescription{Kind: string(f.Kind), Message: f.String()}
}

func (testLinkBackend) PeerFrameBytesLimit() int { return adaptercloud.PeerFrameBytesLimit }

func wrapTestPinned(s *adaptercloud.PinnedStore) cloudport.LinkPinnedStore {
	if s == nil {
		return nil
	}
	return testPinnedStore{PinnedStore: s}
}

type testPinnedStore struct{ *adaptercloud.PinnedStore }

func rawTestPinned(p cloudport.LinkPinnedStore) *adaptercloud.PinnedStore {
	if tp, ok := p.(testPinnedStore); ok {
		return tp.PinnedStore
	}
	return nil
}

func rawTestSpool(s cloudport.Spool) *adaptercloud.Spool {
	if ts, ok := s.(testSpool); ok {
		return ts.Spool
	}
	return nil
}

func (a testPinnedStore) VerifiedProjectAssistantGrant(expectedAccountID, verifiedSender string, verifiedKey ed25519.PublicKey) (cloudport.AssistantViewerGrant, error) {
	g, err := a.PinnedStore.VerifiedProjectAssistantGrant(expectedAccountID, verifiedSender, verifiedKey)
	if err != nil {
		return cloudport.AssistantViewerGrant{}, err
	}
	return cloudport.AssistantViewerGrant{
		PrincipalID: g.PrincipalID, ReaderID: g.ReaderID,
		AuthorizationRevision: g.AuthorizationRevision, Writable: g.Writable, Invited: g.Invited,
	}, nil
}

func wrapTestRoster(r *adaptercloud.Roster) cloudport.Roster {
	if r == nil {
		return nil
	}
	return testRoster{Roster: r}
}

type testRoster struct{ *adaptercloud.Roster }

func (a testRoster) Devices() []cloudport.RosterEntry {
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

func wrapTestSpool(s *adaptercloud.Spool) cloudport.Spool {
	if s == nil {
		return nil
	}
	return testSpool{Spool: s}
}

type testSpool struct{ *adaptercloud.Spool }

func (a testSpool) ReserveRefusal(channel, recipient, logicalID string, bytes int) (uint64, error) {
	return a.Spool.ReserveRefusal(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes)
}
func (a testSpool) ReserveLatestValue(channel, recipient, logicalID string, bytes int) (uint64, error) {
	return a.Spool.ReserveLatestValue(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes)
}
func (a testSpool) ReserveAnswer(channel, recipient, logicalID string, bytes int, headroom bool) (uint64, error) {
	return a.Spool.ReserveAnswer(adaptercloud.SpoolChannel(channel), recipient, logicalID, bytes, headroom)
}
func (a testSpool) IsChannelFull(err error) bool {
	return errors.Is(err, adaptercloud.ErrSpoolCapacity) || errors.Is(err, adaptercloud.ErrSpoolFairness)
}
func (a testSpool) IsLatestValue(channel string) bool {
	return adaptercloud.SpoolChannel(channel).IsLatestValue()
}
func (a testSpool) Readings() (rows, bytes capacity.Reading) { return a.Spool.Readings() }
func (a testSpool) ChannelReadings() (channelBytes, receipts capacity.Reading) {
	return a.Spool.ChannelReadings()
}

func wrapTestTransport(tr *adaptercloud.Transport) cloudport.WireTransport {
	if tr == nil {
		return nil
	}
	return testWireTransport{Transport: tr}
}

type testWireTransport struct{ *adaptercloud.Transport }

func (a testWireTransport) Raw() any { return a.Transport }

func (a testWireTransport) Status() cloudport.TransportStatus {
	s := a.Transport.Status()
	return cloudport.TransportStatus{
		LastClose: s.LastClose, LastCloseKind: string(adaptercloud.KindOfCode(s.LastClose)),
		Connects: s.Connects, Reconnects: s.Reconnects,
		Published: s.Published, Acked: s.Acked, PublishErrors: s.PublishErrors,
		InboundTotal: s.InboundTotal, InboundDropped: s.InboundDropped,
		ConnectedSince: s.ConnectedSince, TokenExpiresAt: s.TokenExpiresAt,
	}
}

type testStatusRecorder struct{ rec *adaptercloud.StatusRecorder }

func (a testStatusRecorder) RawStatusRecorder() any { return a.rec }
