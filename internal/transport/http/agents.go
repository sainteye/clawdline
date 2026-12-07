package http

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// agentPath reads /v1/sessions/{session}/agents/{agent}. Both names are split
// before they are decoded, so an encoded separator can never change the route.
func agentPath(r *http.Request) (sessionID, agentID string, ok bool) {
	rest, cut := strings.CutPrefix(routePath(r), "/v1/sessions/")
	if !cut {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] != "agents" || parts[2] == "" {
		return "", "", false
	}
	return decodeSegment(parts[0]), decodeSegment(parts[2]), true
}

func (s *Server) sessionAgentRoute(w http.ResponseWriter, r *http.Request, sessionID, agentID string) {
	if r.Method != http.MethodGet {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "an agent transcript is a GET")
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
			writeRefusal(w, http.StatusBadRequest, "invalid_cursor", "before must be a positive byte cursor")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.actions().FindForRead(ctx, sessionID)
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	if s.agents == nil {
		writeRefusal(w, http.StatusNotFound, "not_found", "that background agent is not part of this session")
		return
	}
	path, ok := s.agents.AgentPath(item, agentID)
	if !ok {
		writeRefusal(w, http.StatusNotFound, "not_found", "that background agent is not part of this session")
		return
	}
	writeJSON(w, s.agentTranscriptPageBefore(agentID, item, path, limit, before))
}

func (s *Server) agentTranscriptPage(id string, item session.Session, path string, limit int) contract.TranscriptPage {
	return s.agentTranscriptPageBefore(id, item, path, limit, 0)
}

func (s *Server) agentTranscriptPageBefore(id string, item session.Session, path string, limit int, before int64) contract.TranscriptPage {
	if svc := sessionService(s); svc != nil {
		return svc.AgentTranscriptPage(id, item, path, limit, before)
	}
	return contract.TranscriptPage{ID: id, Evidence: contract.EvidenceNone, Entries: []contract.TranscriptEntry{}}
}
