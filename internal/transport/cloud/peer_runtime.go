package cloud

import (
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// PeerRuntime returns a live cloudport.PeerRuntime view backed by this Link,
// remaining current across signing-key rotations.
func (l *Link) PeerRuntime() cloudport.PeerRuntime { return linkPeerRuntime{link: l} }

type linkPeerRuntime struct{ link *Link }

func (r linkPeerRuntime) Identity() cloudport.Identity {
	id, s := r.link.identity, r.link.settings
	return cloudport.Identity{
		AccountID: id.AccountID, MachineID: id.MachineID,
		MachineCredential: id.MachineCredential, Name: id.Name,
		RelayURL: s.RelayURL, APIBase: s.APIBase,
	}
}
func (r linkPeerRuntime) Keys() cloudport.KeySource {
	if r.link.keys == nil {
		return nil
	}
	return r.link.keys
}
func (r linkPeerRuntime) Fingerprint() string { return r.link.Fingerprint() }
func (r linkPeerRuntime) PeerTransport() cloudport.PeerTransport {
	if r.link.transport == nil {
		return nil
	}
	return r.link.transport
}
func (r linkPeerRuntime) AllowCommands() bool      { return r.link.allowCommands() }
func (r linkPeerRuntime) PeerFrameBytesLimit() int { return adaptercloud.PeerFrameBytesLimit }
