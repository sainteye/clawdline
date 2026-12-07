package sessionlifecycle

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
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
		httptransport.WriteActionRefusal(w, err)
		return
	}
	path, ok := s.runtime.AgentPath(item, agentID)
	if !ok {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "that background agent is not part of this session")
		return
	}
	httptransport.WriteJSON(w, s.agentTranscriptPageBefore(agentID, item, path, limit, before))
}

func (s *Service) agentTranscriptPageBefore(id string, item session.Session, path string, limit int, before int64) contract.TranscriptPage {
	page := contract.TranscriptPage{ID: id, Entries: []contract.TranscriptEntry{}}
	var read transcript.Page
	var err error
	switch item.Assistant {
	case session.AssistantClaude:
		read, err = transcript.ReadClaudeAgentBefore(path, limit, before)
	case session.AssistantAntigravity:
		read, err = transcript.ReadAntigravityAgentBefore(path, limit, before)
	default:
		read, err = transcript.ReadCodexBefore(path, limit, before)
	}
	if errors.Is(err, transcript.ErrNoRecord) {
		page.Evidence = contract.EvidenceTranscript
		return page
	}
	if err != nil {
		page.Evidence = contract.EvidenceNone
		page.Note = httptransport.SessionLifecycleRecordNote(err)
		return page
	}
	page.Evidence = contract.EvidenceTranscript
	page.Signature = read.Signature
	entries := make([]contract.TranscriptEntry, 0, len(read.Entries))
	now := time.Now()
	for _, entry := range read.Entries {
		row := s.runtime.TranscriptEntry(entry, now)
		entries = append(entries, row)
	}
	page.Entries, _ = httptransport.BoundedSessionLifecycleTranscriptRows(entries, read.Entries)
	page.NextBefore = read.NextBefore
	if omitted := len(entries) - len(page.Entries); omitted > 0 {
		page.NextBefore = read.Entries[omitted].Before
		page.Truncation = &contract.TranscriptTruncation{Reason: "transcript_byte_budget", EntriesOmittedCount: int64(omitted), BudgetBytes: httptransport.SessionLifecycleTranscriptBudget}
	}
	if read.Unread > 0 {
		page.Unread = &contract.TranscriptUnread{Reason: "transcript_read_window", Bytes: read.Unread, WindowBytes: transcript.ReadBudget}
	}
	return page
}
