package projectassistants

import (
	"net/http"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// A local human-manager ingress only. Cloud's closed source decoder does not
// expose this operation, and a native/machine bearer cannot call it.
func (s *networkHTTP) botNetworkConsentRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := httptransport.AccessOf(r)
	if cloudtransport.ViaCloud(r.Context()) || cloudtransport.CloudViewerOf(r.Context()) != "" || a.IsMachine() || !a.FromGate(s.gate()) {
		paWriteHTTPFailure(w, paHTTPFailure(pa.ScopeDenied, "local_owner"))
		return
	}
	v := a.Revalidate()
	if !v.Allowed || !v.Local {
		paWriteHTTPFailure(w, paHTTPFailure(pa.ScopeDenied, "local_owner"))
		return
	}
	rest, ok := strings.CutPrefix(httptransport.RoutePath(r), "/v1/bot-network/consents/")
	parts := strings.Split(rest, "/")
	authorityID := ""
	if len(parts) > 0 {
		authorityID = httptransport.DecodeSegment(parts[0])
	}
	if !ok || r.Method != http.MethodPost || len(parts) != 2 || parts[1] != "sync" || !paHTTPSafeBotID(authorityID) || r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "bot_cloud_consent"))
		return
	}
	s.projectAssistants.mu.RLock()
	n := s.projectAssistants.network
	s.projectAssistants.mu.RUnlock()
	if n == nil {
		paWriteHTTPFailure(w, paHTTPFailure(pa.Unsupported, "bot_cloud_unconfigured"))
		return
	}
	_, authority, e := n.active(r.Context())
	if e == nil {
		e = authority.SyncConsent(r.Context(), authorityID)
	}
	if e != nil {
		paWriteHTTPFailure(w, e)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"synced": true, "authority_id": authorityID})
}
