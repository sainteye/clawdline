package cloudhttp

// `/v1/cloud/status` — what the line to app.clawdline.com is doing.
//
// **Only this machine's own token reads it.** It names the relay, the control
// plane, the account and machine ids, this machine's key fingerprint and the
// account's enrolled viewers; a paired phone has no use for any of that and a
// tunnel is exactly where it should not go. It is the same rule
// `/v1/diagnostics` keeps, for the same reason.
//
import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/contract"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// cloudStatusRoute answers what the Cloud line is doing.
//
// A daemon with no link registered answers `enabled: false` rather than 404.
// The difference matters to the settings page: a route that is not there means
// "this build has no Cloud", and a route answering `enabled: false` means "this
// build has Cloud and you have not turned it on", and those send a person to
// two different places.
func (s *Service) cloudStatusRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The cloud status is read with GET.")
		return
	}
	if !requireCloudLocal(w, r) {
		return
	}
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		httptransport.WriteJSON(w, cloudtransport.Status{Enabled: false, State: cloudtransport.StateOff})
		return
	}
	status := line.Status()
	if enroll := s.enrollment(); enroll != nil && enroll.Pairing != nil {
		status.Pairing = enroll.Pairing.State()
	}
	httptransport.WriteJSON(w, status)
}

// MARK: pairing

// cloudPairingRoute begins, reads or cancels this machine's one pairing.
//
//	GET    /v1/cloud/pairing   what the pairing in progress is doing
//	POST   /v1/cloud/pairing   show a fresh invitation
//	DELETE /v1/cloud/pairing   stop waiting for one
//
// **This machine's own token only, and that is not a formality.** The `POST`
// answers a link whose fragment carries a one-time secret that hands the
// account's master secret to whoever opens it. A route that a tunnelled phone
// or a Cloud viewer could reach would let a reader of this Mac's sessions mint
// itself a second, fully-paired browser.
func (s *Service) cloudPairingRoute(w http.ResponseWriter, r *http.Request) {
	if !requireCloudLocal(w, r) {
		return
	}
	pairing, ok := s.cloudPairing(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		httptransport.WriteJSON(w, pairing.State())
	case http.MethodPost:
		var body contract.CloudPairingRequest
		if r.Body != nil {
			if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil && err != io.EOF {
				httptransport.WriteAuthRefusal(w, 400, "bad_request", "That request body is not readable JSON.")
				return
			}
		}
		if body.Scope != "" && !validViewerScope(string(body.Scope)) {
			httptransport.WriteAuthRefusal(w, 400, "invalid_viewer_scope", "Choose readonly or operate.")
			return
		}
		state, err := pairing.Begin(r.Context(), string(body.Scope))
		if err != nil {
			writeCloudPairingError(w, err)
			return
		}
		httptransport.WriteJSON(w, state)
	case http.MethodDelete:
		httptransport.WriteJSON(w, pairing.Cancel())
	default:
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request",
			"A pairing is read with GET, started with POST and stopped with DELETE.")
	}
}

// cloudPairingOfferRoute finishes a pairing from a code the person carried.
//
// `POST /v1/cloud/pairing/offer` with `{"offer":"<fragment>"}`. It is the
// desktop path: a browser on another screen shows its own pairing code and
// there is no camera to point at this Mac. The cryptography is the invitation
// path's, exactly; only the way the offer arrived differs.
func (s *Service) cloudPairingOfferRoute(w http.ResponseWriter, r *http.Request) {
	if !requireCloudLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A pairing code is offered with POST.")
		return
	}
	pairing, ok := s.cloudPairing(w)
	if !ok {
		return
	}
	var body contract.CloudPairingOfferRequest
	// The bound is the Swift app's `maxOfferFragmentUTF8Bytes`: a closed offer
	// has bounded ids and fixed-size keys, so four KiB is generous for it and
	// still refuses attacker-sized text before any decoding.
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That request body is not readable JSON.")
		return
	}
	offer := strings.TrimSpace(body.Offer)
	if offer == "" || len(offer) > 4096 {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "A pairing code is 1 to 4096 characters.")
		return
	}
	if body.Scope != "" && !validViewerScope(string(body.Scope)) {
		httptransport.WriteAuthRefusal(w, 400, "invalid_viewer_scope", "Choose readonly or operate.")
		return
	}
	state, err := pairing.Complete(r.Context(), offer, string(body.Scope))
	if err != nil {
		writeCloudPairingError(w, err)
		return
	}
	httptransport.WriteJSON(w, state)
}

// cloudDeviceRoute throws a paired viewer out of this machine.
//
// `POST /v1/cloud/devices/revoke` with `{"device":"<id>"}`. It is local and it
// is immediate: the account's own revocation needs a browser session this
// daemon does not have, and would in any case reach this machine only at the
// next roster refresh.
func (s *Service) cloudDeviceRoute(w http.ResponseWriter, r *http.Request) {
	if !requireCloudLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A viewer is revoked with POST.")
		return
	}
	pairing, ok := s.cloudPairing(w)
	if !ok {
		return
	}
	var body struct {
		Device string `json:"device"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That request body is not readable JSON.")
		return
	}
	device := strings.TrimSpace(body.Device)
	if device == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Name the viewer to revoke.")
		return
	}
	changed, err := pairing.Revoke(device)
	if err != nil {
		writeCloudPairingError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"device": device, "revoked": changed})
}

// cloudRotateRoute replaces this machine's signing key.
//
//	GET  /v1/cloud/keys/rotate   what a rotation would cost
//	POST /v1/cloud/keys/rotate   do it, with `{"confirm": true}`
//
// The GET exists so that the question a person is asked has names in it. Every
// browser that pinned the old key stops being able to verify this machine, and
// "are you sure" is not a useful sentence unless it says which browsers.
func (s *Service) cloudRotateRoute(w http.ResponseWriter, r *http.Request) {
	if !requireCloudLocal(w, r) {
		return
	}
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if cloudRuntimeUnavailable(w, line) {
		return
	}
	if !ok {
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_off", "The Cloud line is off in this app's settings.")
		return
	}
	holder, ok := line.(httptransport.CloudPairingLine)
	if !ok {
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_off", "This Cloud line cannot rotate a key.")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		httptransport.WriteJSON(w, map[string]any{"repair": holder.RotationCost()})
	case http.MethodPost:
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body)
		}
		outcome, err := holder.RotateSigningKey(r.Context(), body.Confirm)
		if errors.Is(err, cloudtransport.ErrRotationUnconfirmed) {
			httptransport.MarkFixedRefusalKey(w, httptransport.FixedRefusalKey(err.Error()))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(rotationConfirmationWire(err, outcome.Repair))
			return
		}
		if err != nil {
			writeCloudPairingError(w, err)
			return
		}
		httptransport.WriteJSON(w, outcome)
	default:
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request",
			"A rotation is previewed with GET and done with POST.")
	}
}

func rotationConfirmationWire(err error, repair any) map[string]any {
	refusal := map[string]any{"code": "confirm_required", "message": err.Error()}
	if err == cloudtransport.ErrRotationUnconfirmed {
		if key := httptransport.FixedRefusalKey(err.Error()); key != "" {
			refusal["detail_key"] = key
		}
	}
	return map[string]any{
		"error":   refusal,
		"repair":  repair,
		"confirm": "post {\"confirm\": true} to rotate anyway",
	}
}

// cloudPairing answers the link's pairing, or writes the refusal that says why
// there is none.
func (s *Service) cloudPairing(w http.ResponseWriter) (*enrollment.Pairing, bool) {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if cloudRuntimeUnavailable(w, line) {
		return nil, false
	}
	if !ok {
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_off",
			"The Cloud line is off in this app's settings.")
		return nil, false
	}
	enroll := s.enrollment()
	if enroll == nil || enroll.Pairing == nil {
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in",
			"This machine is not connected to a Clawdline Cloud account. Run `clawdline cloud login` first.")
		return nil, false
	}
	return enroll.Pairing, true
}

// requireCloudLocal never mistakes the router's local bearer for the viewer.
func requireCloudLocal(w http.ResponseWriter, r *http.Request) bool {
	if cloudtransport.ViaCloud(r.Context()) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Only this machine's own token may manage devices.")
		return false
	}
	return httptransport.RequireLocal(w, r)
}

// cloudViewerScopeRoute is machine-local only: POST {device, scope}.
func (s *Service) cloudViewerScopeRoute(w http.ResponseWriter, r *http.Request) {
	if !requireCloudLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, 405, "bad_request", "A viewer grant is changed with POST.")
		return
	}
	var body contract.CloudViewerGrantRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		httptransport.WriteAuthRefusal(w, 400, "bad_request", "That request body is not readable JSON.")
		return
	}
	if strings.TrimSpace(body.Device) == "" || !validViewerScope(string(body.Scope)) {
		httptransport.WriteAuthRefusal(w, 400, "invalid_viewer_scope", "Name a pinned viewer and choose readonly or operate.")
		return
	}
	pairing, ok := s.cloudPairing(w)
	if !ok {
		return
	}
	if err := pairing.SetViewerScope(body.Device, string(body.Scope)); err != nil {
		writeCloudGrantError(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.CloudViewerGrantResponse{Device: body.Device, Scope: body.Scope})
}

func cloudRuntimeUnavailable(w http.ResponseWriter, line httptransport.CloudLine) bool {
	if !httptransport.CloudRuntimeBlocked(line) {
		return false
	}
	httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "cloud_runtime_unavailable", "The Cloud connection is not available in this daemon.")
	return true
}
