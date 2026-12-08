package cloudwiring

import (
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/publish"
)

// NewPublisher assembles a snapshot Publisher wired to link's live PublishHost.
// Returns nil when link is nil, disabled, or not signed in.
func NewPublisher(link *cloudtransport.Link) *publish.Publisher {
	if link == nil {
		return nil
	}
	spec, ok := link.PublishSpec()
	if !ok {
		return nil
	}
	host := link.PublishHost()
	return &publish.Publisher{
		Descriptor: publish.Descriptor{
			MachineID:        spec.MachineID,
			MachineName:      spec.MachineName,
			Platform:         spec.Platform,
			Version:          spec.Version,
			APILevel:         spec.APILevel,
			ReadContentV1:    spec.ReadContentV1,
			SessionCarrierV1: spec.SessionCarrierV1,
		},
		OperationAccess: host.OperationAccess,
		Router:          spec.Router,
		Sessions:        spec.Sessions,
		PromptChanges:   spec.PromptChanges,
		Fresh:           spec.Fresh,
		Look:            spec.Look,
		Publish:         host.PublishSnapshot,
		DirectWatching:  host.DirectWatching,
		ConnectionState: host.ConnectionState,
		WatchesTerminal: host.WatchesTerminal,
		ProbeAckTimeout: spec.ProbeAckTimeout,
		Log:             spec.Log,
		Now:             spec.Now,
	}
}
