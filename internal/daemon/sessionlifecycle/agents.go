package sessionlifecycle

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// agentPath reads /v1/sessions/{session}/agents/{agent}. Both names are split
// before they are decoded, so an encoded separator can never change the route.
func agentPath(r *http.Request) (sessionID, agentID string, ok bool) {
	rest, cut := strings.CutPrefix(httptransport.RoutePath(r), "/v1/sessions/")
	if !cut {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] != "agents" || parts[2] == "" {
		return "", "", false
	}
	return httptransport.DecodeSegment(parts[0]), httptransport.DecodeSegment(parts[2]), true
}

func (s *Service) sessionAgentRoute(w http.ResponseWriter, r *http.Request, sessionID, agentID string) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "an agent transcript is a GET")
		return
	}
	limit := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = min(max(n, 1), 1000)
	}
	before := int64(0)
	if r.URL.Query().Has("before") {
		raw := r.URL.Query().Get("before")
		var err error
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_cursor", "before must be a positive byte cursor")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.runtime.Actions().FindForRead(ctx, sessionID)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	path, ok := s.runtime.AgentPath(item, agentID)
	if !ok {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "that background agent is not part of this session")
		return
	}
	project := s.runtime.AgentTranscriptPage
	if project == nil {
		httptransport.WriteJSON(w, contract.TranscriptPage{ID: agentID, Evidence: contract.EvidenceNone, Entries: []contract.TranscriptEntry{}})
		return
	}
	httptransport.WriteJSON(w, project(agentID, item, path, limit, before))
}
