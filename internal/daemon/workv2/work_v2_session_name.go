package workv2

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// agentNameItemSession names the new Session opened for an item's current
// Board assignment; usually that Session names itself. The naming choice comes from the Root's existing
// reasoning turn; this route starts no model or other external call.
func (s *workCore) agentNameItemSession(w http.ResponseWriter, r *http.Request, itemID string) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, capacity.WorkV2BodyBytes))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "A work-system request is at most 96 KiB.")
		return
	}
	if !utf8.Valid(raw) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_title", "The Session name must be valid UTF-8.")
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		Title     string `json:"title"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_request", "The body is not a valid naming request.")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_request", "A naming request contains one JSON object.")
		return
	}
	title := sessionfeatures.NormalizedSessionTitle(body.Title)
	if title == "" || !sessionfeatures.SessionTitleWithinLimit(title) || len(title) > dispatchsvc.AssignmentLabelLimit() {
		httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, "invalid_title", "The Session name must be one nonempty line of at most 200 characters and 200 UTF-8 bytes.")
		return
	}
	if strings.TrimSpace(body.SessionID) == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "session_required", "Name the owning Session's conversation id.")
		return
	}
	named, owner, err := s.workV2().NameOwnedSession(r.Context(), itemID, body.SessionID, title)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	var display *string
	if live, err := s.runtime.Broker.Actions.LiveRootSession(r.Context(), owner); err == nil {
		shown := s.runtime.SessionDisplayLabel(r.Context(), live)
		display = &shown
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "stored_title": named.Label, "display_title": display})
}
