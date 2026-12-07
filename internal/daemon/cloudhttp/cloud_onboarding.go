package cloudhttp

// Local Cloud onboarding. A browser holding this daemon's own token can start
// device authorization, enable the line, and approve effectful Cloud requests.
// Account approval never grants operation rights by itself.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// SetCloudReload installs the daemon's bounded line replacement operation.
// A test server without a running daemon may leave it unset.
func (s *Service) SetCloudReload(reload func() error) { s.cloudReload = reload }

func (s *Service) cloudEnabledRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The Cloud switch is changed with POST.")
		return
	}
	on, ok := readCloudSwitch(w, r)
	if !ok {
		return
	}
	if on {
		if found, err := s.machineIdentityExists(); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		} else if !found {
			httptransport.WriteAuthRefusal(w, http.StatusConflict, "cloud_not_signed_in", "Approve this machine's Cloud sign-in before connecting.")
			return
		}
		if s.cloudReload == nil {
			httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "cloud_runtime_unavailable", "The Cloud connection is not available in this daemon.")
			return
		}
	}
	settings, err := s.readCloudSettings()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	reloadNeeded := settings.Enabled != on
	if settings.Enabled != on {
		if err := s.setCloudEnabled(on); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	if on && !reloadNeeded {
		line, present := httptransport.RegisteredCloudLine(s.stateDir)
		reloadNeeded = !present || !line.Status().Enabled || line.Status().State == "stopped"
	}
	if reloadNeeded && s.cloudReload != nil {
		if err := s.cloudReload(); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	httptransport.WriteJSON(w, map[string]bool{"enabled": on})
}

// cloudCommandsRoute acknowledges the older setup guide's enable request.
// The Cloud connection now owns machine-wide access.
func (s *Service) cloudCommandsRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The legacy Cloud setup request requires POST.")
		return
	}
	on, ok := readCloudSwitch(w, r)
	if !ok {
		return
	}
	if !on {
		httptransport.WriteAuthRefusal(w, http.StatusGone, "bad_request", "Cloud operations follow this machine's Cloud connection and the device's grant.")
		return
	}
	settings, err := s.readCloudSettings()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]bool{"commands": settings.Enabled})
}

// cloudDirectRoute changes the machine's shared Terminal and Session carrier.
// Replacing an enabled line retires its current direct peers immediately.
func (s *Service) cloudDirectRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The direct connection switch is changed with POST.")
		return
	}
	on, ok := readCloudSwitch(w, r)
	if !ok {
		return
	}
	settings, err := s.readCloudSettings()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	if settings.Enabled && s.cloudReload == nil {
		httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "cloud_runtime_unavailable", "The Cloud connection is not available in this daemon.")
		return
	}
	if settings.TerminalDirect != on {
		if err := s.setTerminalDirect(on); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	if settings.Enabled {
		if err := s.cloudReload(); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	httptransport.WriteJSON(w, map[string]bool{"terminal_direct": on})
}

// cloudDirectLocalNetworkRoute changes whether the direct carrier may use
// private IPv4 addresses on the same network. Like the direct switch it
// replaces an enabled line, which retires the current direct peers, so every
// later offer and answer is filtered by the new choice.
func (s *Service) cloudDirectLocalNetworkRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The same-network connection switch is changed with POST.")
		return
	}
	on, ok := readCloudSwitch(w, r)
	if !ok {
		return
	}
	settings, err := s.readCloudSettings()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	// A paired Cloud viewer may only enable this one setting. The bridge's
	// write gate has already rechecked its permission. Keep the relay alive
	// for the receipt; subsequent candidate exchanges read the new policy.
	if cloudtransport.ViaCloud(r.Context()) {
		if !on || cloudtransport.CloudViewerOf(r.Context()) == "" || !settings.Enabled || !settings.TerminalDirect {
			httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This machine must have Cloud and direct connections enabled to enable same-network connections.")
			return
		}
		if err := s.setDirectLocalNetwork(true); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, map[string]bool{"direct_local_network": true})
		return
	}
	if settings.Enabled && s.cloudReload == nil {
		httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "cloud_runtime_unavailable", "The Cloud connection is not available in this daemon.")
		return
	}
	if settings.DirectLocalNetwork != on {
		if err := s.setDirectLocalNetwork(on); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	if settings.Enabled {
		if err := s.cloudReload(); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
	}
	httptransport.WriteJSON(w, map[string]bool{"direct_local_network": on})
}

func readCloudSwitch(w http.ResponseWriter, r *http.Request) (bool, bool) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, daemonports.SettingsRequestBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Enabled == nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Send {\"enabled\": true} or {\"enabled\": false}.")
		return false, false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Send one JSON object only.")
		return false, false
	}
	return *body.Enabled, true
}
