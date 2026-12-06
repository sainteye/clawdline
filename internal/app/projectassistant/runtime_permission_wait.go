package projectassistant

import (
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// offeredPermission checks a native permission request against the turn it
// names and returns the pending offer with that turn waiting for it.
func offeredPermission(a *runtimeActor, e ProtocolEvent, t pa.Turn) (pa.PermissionOffer, pa.Turn, error) {
	p := *e.Permission
	if strings.HasPrefix(p.NativeRequestID, sourcePermissionPrefix) || strings.HasPrefix(p.ID, sourcePermissionPrefix) {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.ScopeDenied, "source_permission_namespace")
	}
	if a.sessionState.isClosing() {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.StaleGeneration, "permission_session")
	}
	if p.Fence != e.Fence || p.TurnID != t.ID || p.NativeRequestID == "" || p.ID == "" {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.ScopeDenied, "permission")
	}
	p.State = pa.PermissionPending
	waiting, err := t.WaitForPermission()
	return p, waiting, err
}
