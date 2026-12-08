package cloud

import (
	"errors"
	"sync"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

func testOpenSettings(dir string, foreignDirs ...string) cloudport.SettingsReader {
	file := nextconfig.Open(dir, foreignDirs...)
	return func() (cloudport.Settings, error) {
		s, err := adaptercloud.ReadSettings(file)
		if err != nil {
			return cloudport.Settings{}, err
		}
		return cloudport.Settings{
			Enabled: s.Enabled, RelayURL: s.RelayURL, APIBase: s.APIBase,
			AppOrigin: s.AppOrigin, MachineName: s.MachineName,
			TerminalDirect: s.TerminalDirect, DirectLocalNetwork: s.DirectLocalNetwork,
			DirectUDPPort: s.DirectUDPPort, DirectPublicIP: s.DirectPublicIP,
		}, nil
	}
}

func testOpenKeys(dir string, foreignDirs ...string) (cloudport.KeyStore, error) {
	return cloudkeys.Open(dir, foreignDirs...)
}

func testOpenLink(opts LinkOptions) (*Link, *enrollment.RekeyController, error) {
	var rekey *enrollment.RekeyController
	if opts.OpenSettings == nil {
		opts.OpenSettings = testOpenSettings
	}
	if opts.OpenKeys == nil {
		opts.OpenKeys = testOpenKeys
	}
	if opts.Backend == nil {
		opts.Backend = testLinkBackend{}
	}
	if opts.ContentKeyRuntime && opts.OnContentEpoch == nil {
		rekey = &enrollment.RekeyController{}
		opts.OnContentEpoch = func(host cloudport.RekeyHost) (func([]byte) error, func(domaincloud.RevocationIntent) error, *sync.Mutex) {
			rekey.Host = host
			return rekey.EnqueueRekey, rekey.ResumeRevocation, &rekey.Mu
		}
	}
	link, err := Open(opts)
	return link, rekey, err
}

func testPreflight(opts LinkOptions) enrollment.PreflightReport {
	readSettings := testOpenSettings(opts.Dir, opts.ForeignDirs...)
	return enrollment.Preflight(cloudport.PreflightProbe{
		ReadSettings: readSettings,
		OpenKeys: func() (cloudport.KeyStore, bool, error) {
			ks, err := cloudkeys.Open(opts.Dir, opts.ForeignDirs...)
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

func openTestLinkOnly(opts LinkOptions) (*Link, error) {
	l, _, err := testOpenLink(opts)
	return l, err
}

func testReadSettingsFile(file *nextconfig.File) cloudport.SettingsReader {
	return func() (cloudport.Settings, error) {
		s, err := adaptercloud.ReadSettings(file)
		if err != nil {
			return cloudport.Settings{}, err
		}
		return cloudport.Settings{
			Enabled: s.Enabled, RelayURL: s.RelayURL, APIBase: s.APIBase,
			AppOrigin: s.AppOrigin, MachineName: s.MachineName,
			TerminalDirect: s.TerminalDirect, DirectLocalNetwork: s.DirectLocalNetwork,
			DirectUDPPort: s.DirectUDPPort, DirectPublicIP: s.DirectPublicIP,
		}, nil
	}
}

func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
