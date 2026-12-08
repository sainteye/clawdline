package cloudhttp

import (
	"errors"
	"net/http"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func validViewerScope(scope string) bool { return domaincloud.ValidViewerScope(scope) }

func writeCloudPairingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, cloudtransport.ErrLinkRetired):
		httptransport.WriteRawAuthRefusal(w, http.StatusServiceUnavailable, "cloud_runtime_unavailable", err.Error())
	case errors.Is(err, domaincloud.ErrPairingUnavailable):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in", err.Error())
	case errors.Is(err, domaincloud.ErrPairingPending):
		httptransport.WriteAuthRefusal(w, http.StatusAccepted, "pairing_pending", err.Error())
	case errors.Is(err, domaincloud.ErrInvitationGone):
		httptransport.WriteRawAuthRefusal(w, http.StatusConflict, "pairing_expired", err.Error())
	case errors.Is(err, domaincloud.ErrPairingUnknown):
		httptransport.WriteRawAuthRefusal(w, http.StatusNotFound, "unknown_pairing", err.Error())
	case errors.Is(err, domaincloud.ErrPairingRefused):
		httptransport.WriteRawAuthRefusal(w, http.StatusForbidden, "pairing_refused", err.Error())
	default:
		httptransport.WriteRawAuthRefusal(w, http.StatusBadRequest, "pairing_failed", err.Error())
	}
}

func writeCloudGrantError(w http.ResponseWriter, err error) {
	if errors.Is(err, enrollment.ErrViewerScopeApplied) {
		httptransport.WriteAuthRefusal(w, 503, "viewer_scope_applied_cleanup_failed", "The viewer scope was saved, but terminal leases could not be revalidated. Retry the same grant.")
		return
	}
	if errors.Is(err, domaincloud.ErrViewerNotPinned) {
		httptransport.WriteAuthRefusal(w, 404, "viewer_not_pinned", "The viewer has no active local pin.")
		return
	}
	writeCloudPairingError(w, err)
}

func writeBrowserInviteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domaincloud.ErrPairingUnavailable):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in", err.Error())
	case errors.Is(err, enrollment.ErrInviteExpiry):
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "invite_expiry", err.Error())
	case errors.Is(err, enrollment.ErrInviteNoRoom):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "invite_limit", err.Error())
	case errors.Is(err, enrollment.ErrInviteUnknown):
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "unknown_invite", err.Error())
	case errors.Is(err, enrollment.ErrInviteNotWaiting):
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "invite_not_waiting", err.Error())
	case errors.Is(err, domaincloud.ErrInviteUnusable):
		httptransport.WriteAuthRefusal(w, http.StatusGone, "invite_gone", err.Error())
	default:
		httptransport.WriteAuthRefusal(w, http.StatusBadGateway, "invite_failed", "The browser invitation could not be completed.")
	}
}
