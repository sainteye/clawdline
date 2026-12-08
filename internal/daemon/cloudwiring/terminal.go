package cloudwiring

import (
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

// NewTerminalService assembles a terminal and direct-carrier service wired to
// link's live TerminalHost. Returns nil when link is nil.
func NewTerminalService(link *cloudtransport.Link) *cloudterminal.Service {
	if link == nil {
		return nil
	}
	return cloudterminal.New(link.TerminalHost())
}
