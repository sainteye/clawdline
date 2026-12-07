package cloudhttp

import (
	"errors"
	"net/http"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func validViewerScope(scope string) bool { return adaptercloud.ValidViewerScope(scope) }

// writeCloudPairingError turns the typed refusals into one sentence and one
// status, so that "wait" and "start again" are told apart by a caller that
// reads neither Go errors nor English.
func writeCloudPairingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, cloudtransport.ErrPairingUnavailable):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in", err.Error())
	case errors.Is(err, adaptercloud.ErrPairingPending):
		httptransport.WriteAuthRefusal(w, http.StatusAccepted, "pairing_pending", err.Error())
	case errors.Is(err, adaptercloud.ErrInvitationGone):
		httptransport.WriteRawAuthRefusal(w, http.StatusConflict, "pairing_expired", err.Error())
	case errors.Is(err, adaptercloud.ErrPairingUnknown):
		httptransport.WriteRawAuthRefusal(w, http.StatusNotFound, "unknown_pairing", err.Error())
	case errors.Is(err, adaptercloud.ErrPairingRefused):
		httptransport.WriteRawAuthRefusal(w, http.StatusForbidden, "pairing_refused", err.Error())
	default:
		httptransport.WriteRawAuthRefusal(w, http.StatusBadRequest, "pairing_failed", err.Error())
	}
}

func writeCloudGrantError(w http.ResponseWriter, err error) {
	if errors.Is(err, cloudtransport.ErrViewerScopeApplied) {
		httptransport.WriteAuthRefusal(w, 503, "viewer_scope_applied_cleanup_failed", "The viewer scope was saved, but terminal leases could not be revalidated. Retry the same grant.")
		return
	}
	if errors.Is(err, adaptercloud.ErrViewerNotPinned) {
		httptransport.WriteAuthRefusal(w, 404, "viewer_not_pinned", "The viewer has no active local pin.")
		return
	}
	writeCloudPairingError(w, err)
}

func writeBrowserInviteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, cloudtransport.ErrPairingUnavailable):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in", err.Error())
	case errors.Is(err, cloudtransport.ErrInviteExpiry):
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "invite_expiry", err.Error())
	case errors.Is(err, cloudtransport.ErrInviteNoRoom):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "invite_limit", err.Error())
	case errors.Is(err, cloudtransport.ErrInviteUnknown):
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "unknown_invite", err.Error())
	case errors.Is(err, cloudtransport.ErrInviteNotWaiting):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "invite_not_waiting", err.Error())
	case errors.Is(err, adaptercloud.ErrInviteUnusable):
		httptransport.WriteAuthRefusal(w, http.StatusGone, "invite_gone", err.Error())
	default:
		httptransport.WriteAuthRefusal(w, http.StatusBadGateway, "invite_failed", "The browser invitation could not be completed.")
	}
}
