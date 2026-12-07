package cloudhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type remoteInspector interface {
	InspectPeer(context.Context, agenthandoff.Endpoint, string, string) ([]byte, error)
}

// PeerInventory uses the same Project IDs that dispatch resolves locally, and
// the same Session projection as the Console. It never returns a transcript.
func (s *Service) PeerInventory(ctx context.Context) ([]byte, error) {
	if s.runtime.Inventory == nil {
		return nil, errors.New("remote_inventory_unavailable")
	}
	projects, sessions, assistants := s.runtime.Inventory(ctx)
	return json.Marshal(map[string]any{"machine_id": s.executionMachine(), "at": time.Now().Unix(),
		"projects": projects, "sessions": sessions, "assistants": assistants})
}

func (s *Service) remotePair(ctx context.Context, machine, id string) (string, error) {
	st, err := s.openPeerStore()
	if err != nil {
		return "", errors.New("remote_store_unavailable")
	}
	defer st.Close()
	pairs, err := st.ListPairs(ctx)
	if err != nil {
		return "", errors.New("remote_store_unavailable")
	}
	selected := ""
	for _, p := range pairs {
		if p.SourceMachineID != s.executionMachine() || p.TargetMachineID != machine ||
			p.TargetSignature == "" || !p.RevokedAt.IsZero() || !time.Now().Before(p.ExpiresAt) || (id != "" && id != p.ID) {
			continue
		}
		if selected != "" {
			return "", errors.New("remote_pair_ambiguous")
		}
		selected = p.ID
	}
	if selected == "" {
		return "", errors.New("remote_pair_inactive")
	}
	return selected, nil
}

func (s *Service) remoteInspectRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST")
		return
	}
	var input struct {
		MachineID     string `json:"machine_id"`
		PairID        string `json:"pair_id"`
		SourceSession string `json:"source_session"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, agenthandoff.MaxBodyBytes))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.MachineID == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A target machine and current source Session are required.")
		return
	}
	source, err := s.currentRemoteSession(r.Context(), input.SourceSession)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "remote_source_unverified", "The source Session is not current.")
		return
	}
	pair, err := s.remotePair(r.Context(), input.MachineID, input.PairID)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, err.Error(), "No unique active outgoing pair covers this machine.")
		return
	}
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	inspector, supported := line.(remoteInspector)
	if !ok || !supported {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "remote_discovery_unavailable", "The machine inventory line is unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	body, err := inspector.InspectPeer(ctx, source, input.MachineID, pair)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, err.Error(), "The remote inventory could not be verified; no work was started.")
		return
	}
	var result map[string]any
	if json.Unmarshal(body, &result) != nil {
		httptransport.WriteRefusal(w, http.StatusBadGateway, "remote_inventory_invalid", "The machine returned an invalid inventory.")
		return
	}
	if code, _ := result["error"].(string); code != "" {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, code, "The target could not read its inventory.")
		return
	}
	result["pair_id"] = pair
	result["source"] = source
	httptransport.WriteJSON(w, result)
}

func (s *Service) remoteInboxRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET")
		return
	}
	current, err := s.currentRemoteSession(r.Context(), r.URL.Query().Get("session_id"))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "remote_source_unverified", "The current Session cannot be verified.")
		return
	}
	id := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/remote/inbox/")
	st, err := s.openPeerStore()
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "remote_store_unavailable", "The inbox is unavailable.")
		return
	}
	defer st.Close()
	item, err := st.Inbox(r.Context(), id)
	if err != nil || item.Request.Target != current {
		httptransport.WriteRefusal(w, http.StatusNotFound, "peer_request_missing", "No message belongs to this Session execution.")
		return
	}
	httptransport.WriteJSON(w, item)
}
