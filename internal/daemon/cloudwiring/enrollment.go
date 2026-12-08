package cloudwiring

import (
	"context"
	"errors"
	"sync"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

// OpenKeyStore adapts cloudkeys.Open to cloudport.KeyStoreOpener.
func OpenKeyStore(dir string, foreignDirs ...string) (cloudport.KeyStore, error) {
	return cloudkeys.Open(dir, foreignDirs...)
}

// OpenSettings adapts nextconfig.Open + adaptercloud.ReadSettings to cloudport.SettingsOpener.
func OpenSettings(dir string, foreignDirs ...string) cloudport.SettingsReader {
	file := nextconfig.Open(dir, foreignDirs...)
	return func() (cloudport.Settings, error) {
		s, err := adaptercloud.ReadSettings(file)
		if err != nil {
			return cloudport.Settings{}, err
		}
		return toPortSettings(s), nil
	}
}

func toPortSettings(s adaptercloud.Settings) cloudport.Settings {
	return cloudport.Settings{
		Enabled: s.Enabled, RelayURL: s.RelayURL, APIBase: s.APIBase,
		AppOrigin: s.AppOrigin, MachineName: s.MachineName,
		TerminalDirect: s.TerminalDirect, DirectLocalNetwork: s.DirectLocalNetwork,
		DirectUDPPort: s.DirectUDPPort, DirectPublicIP: s.DirectPublicIP,
	}
}

// NewIdentityPairingRunner adapts adaptercloud.MachineIdentityPairing to cloudport.IdentityPairingRunner.
func NewIdentityPairingRunner(apiBase, credential, keysDir string) cloudport.IdentityPairingRunner {
	client := &adaptercloud.IdentityClient{
		BaseURL:    apiBase,
		Credential: func(context.Context) (string, error) { return credential, nil },
	}
	epochs := adaptercloud.ContentEpochStore{Dir: keysDir}
	return func(ctx context.Context, req cloudport.IdentityPairingRun) (domaincloud.IdentityPairingResult, error) {
		m := &adaptercloud.MachineIdentityPairing{
			Client: client, MachineKey: req.MachineKey, Master: req.Master,
			ContentState: req.ContentState, Epochs: epochs, Now: req.Now,
			Show: req.Show, Approve: req.Approve, Authorize: req.Authorize,
			Reserve: req.Reserve, Complete: req.Complete,
		}
		return m.Run(ctx, req.AccountID)
	}
}

// Preflight runs enrollment.Preflight wired to local nextconfig, cloudkeys, and identity store.
func Preflight(dir string, foreignDirs ...string) enrollment.PreflightReport {
	readSettings := OpenSettings(dir, foreignDirs...)
	return enrollment.Preflight(cloudport.PreflightProbe{
		ReadSettings: readSettings,
		OpenKeys: func() (cloudport.KeyStore, bool, error) {
			ks, err := cloudkeys.Open(dir, foreignDirs...)
			return ks, errors.Is(err, cloudkeys.ErrForeignDir), err
		},
		LoadIdentity: func(keysDir string) (cloudport.Identity, bool, error) {
			id, found, err := adaptercloud.NewIdentityStore(keysDir).Load()
			return cloudport.Identity{
				AccountID: id.AccountID, MachineID: id.MachineID,
				MachineCredential: id.MachineCredential, Name: id.Name, APIBase: id.APIBase,
			}, found, err
		},
		CheckEnvironment: func(id cloudport.Identity, s cloudport.Settings) error {
			return adaptercloud.CheckEnvironment(
				adaptercloud.Identity{AccountID: id.AccountID, MachineID: id.MachineID, APIBase: id.APIBase},
				adaptercloud.Settings{APIBase: s.APIBase, RelayURL: s.RelayURL, AppOrigin: s.AppOrigin},
			)
		},
	})
}

// EnrollmentSet bundles the wired enrollment services for one Cloud line.
type EnrollmentSet struct {
	Pairing  *enrollment.Pairing
	Identity *enrollment.IdentityPairing
	Invites  *enrollment.BrowserInvites
	Rekey    *enrollment.RekeyController
}

// OpenLink opens a Cloud Link with adapter-backed settings, keys, and rekey wiring,
// returning both the Link and its assembled EnrollmentSet (nil when disabled or not signed in).
func OpenLink(opts cloudtransport.LinkOptions) (*cloudtransport.Link, *EnrollmentSet, error) {
	var rekey *enrollment.RekeyController
	if opts.OpenSettings == nil {
		opts.OpenSettings = OpenSettings
	}
	if opts.OpenKeys == nil {
		opts.OpenKeys = OpenKeyStore
	}
	if opts.Backend == nil {
		opts.Backend = DefaultLinkBackend()
	} else if cloudport.IsNilInterface(opts.Backend) {
		return nil, nil, errors.New("cloudwiring: typed-nil LinkBackend is not allowed")
	}
	if opts.ContentKeyRuntime {
		if opts.OnContentEpoch != nil {
			return nil, nil, errors.New("cloudwiring: custom OnContentEpoch is not supported by OpenLink")
		}
		rekey = &enrollment.RekeyController{
			RosterDeadline: cloudtransport.CloudTerminalRosterDeadlineLimit * time.Second,
		}
		var bindHost sync.Once
		opts.OnContentEpoch = func(host cloudport.RekeyHost) (func([]byte) error, func(domaincloud.RevocationIntent) error, *sync.Mutex) {
			bindHost.Do(func() { rekey.Host = host })
			return rekey.EnqueueRekey, rekey.ResumeRevocation, &rekey.Mu
		}
		opts.RawRekeyContext = rekey.EnqueueRekeyWithSender
	}
	link, err := cloudtransport.Open(opts)
	if err != nil || !link.Enabled() {
		return link, nil, err
	}
	info, ok := link.EnrollmentInfo()
	if !ok {
		return link, nil, nil
	}
	client := adaptercloud.NewAccountClient(info.Identity.APIBase)
	p := &enrollment.Pairing{
		AccountID: info.Identity.AccountID, MachineID: info.Identity.MachineID,
		Credential: info.Identity.MachineCredential, AppOrigin: info.AppOrigin,
		Client: client, Keys: link.PairingKeys, Pinned: info.Pinned,
		OnRevoke: info.OnRevoke, OnScopeChange: info.OnScopeChange,
		Now: opts.Now, Log: opts.Log,
	}
	p.OnInvitedRevoke = func(device string) error {
		ctx, cancel := context.WithTimeout(context.Background(), adaptercloud.OpeningTimeout)
		defer cancel()
		return client.RevokeInvitedBrowser(ctx, info.Identity.MachineCredential, device)
	}
	idPairing := &enrollment.IdentityPairing{
		AccountID: info.Identity.AccountID, AppOrigin: info.AppOrigin,
		Keys: link.PairingKeys, Now: opts.Now, Log: opts.Log,
		Run: NewIdentityPairingRunner(info.Identity.APIBase, info.Identity.MachineCredential, info.KeysDir),
	}
	invites := &enrollment.BrowserInvites{
		AccountID: info.Identity.AccountID, MachineID: info.Identity.MachineID,
		Credential: info.Identity.MachineCredential, Client: client,
		Keys: link.PairingKeys, Pinned: info.Pinned, Revoke: p.Revoke,
		Now: opts.Now, Log: opts.Log,
	}
	if rekey != nil && info.ContentState != nil {
		p.Authority, p.Generation, p.ContentState, p.RevokeContent = &rekey.Mu, &rekey.Generation, info.ContentState, rekey.RevokeViewer
		idPairing.Authority, idPairing.Generation, idPairing.ContentState, idPairing.Pinned = &rekey.Mu, &rekey.Generation, info.ContentState, info.Pinned
		invites.Authority, invites.ContentState = &rekey.Mu, info.ContentState
	}
	return link, &EnrollmentSet{Pairing: p, Identity: idPairing, Invites: invites, Rekey: rekey}, nil
}
