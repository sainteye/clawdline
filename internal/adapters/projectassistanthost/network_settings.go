package projectassistanthost

import "context"

// An unconfigured namespace preserves harmless preferences without claiming
// account authorization. It is never promoted into a configured account.
func (h *Host) networkAccount(ctx context.Context) (string, error) {
	if h.o.Network.Account != nil {
		return h.o.Network.Account(ctx)
	}
	if net := hostNetworkService(h); net != nil {
		return net.AccountID(), nil
	}
	return "unconfigured:" + h.o.MachineID, nil
}
