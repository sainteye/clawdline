// Package cloudwiring is the single daemon-layer composition seam that injects
// concrete adapter implementations into internal/transport/cloud/* subsystems.
package cloudwiring

import (
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	cloudpeer "github.com/sainteye/clawdline/internal/transport/cloud/peer"
)

// OpenPeerStore adapts peerstore.Open to cloudport.PeerStoreOpener.
func OpenPeerStore(dir string) (cloudport.PeerStore, error) {
	return peerstore.Open(dir)
}

// OpenPeerAccount adapts adaptercloud.NewAccountClient to cloudport.PeerAccountOpener.
func OpenPeerAccount(apiBase string) cloudport.PeerAccountClient {
	return adaptercloud.NewAccountClient(apiBase)
}

// NewPeerService wires a cloud peer Service against the real SQLite peerstore
// and Cloud control-plane account client.
func NewPeerService(runtime cloudport.PeerRuntime, hooks cloudport.PeerHooks) *cloudpeer.Service {
	return cloudpeer.New(runtime, hooks, OpenPeerStore, OpenPeerAccount)
}
