package antigravity

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// OwnedHistory serves saved pages offline and native pages from metadata only.
func (s *Service) OwnedHistory(ctx context.Context, place projects.Place, assistant, cursor string, limit int) (contract.PastSessionList, error) {
	h := s.OwnedHost(session.Assistant(assistant))
	if h == nil {
		return contract.PastSessionList{}, ownedAntigravityUnavailable()
	}
	var rows []antigravitysession.Past
	var next string
	var err error
	if !strings.HasPrefix(cursor, "native:") {
		rows, next, err = h.Past(ctx, place.Path, cursor, limit)
	}
	if strings.HasPrefix(cursor, "native:") || (err == nil && len(rows) == 0 && cursor == "") {
		rows, next, err = h.NativePast(ctx, place.Path, strings.TrimPrefix(cursor, "native:"))
		if next != "" {
			next = "native:" + next
		}
	} else if err == nil && next == "" {
		next = "native:"
	}
	if err != nil {
		return contract.PastSessionList{}, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "provider_history_unavailable", Message: err.Error(), App: ownedLabel(assistant)}
	}
	out := contract.PastSessionList{At: time.Now().Unix(), Place: place.ID, Assistant: assistant, More: next != "", NextCursor: next, Sessions: []contract.PastSession{}}
	for _, row := range rows {
		at := int64(0)
		if !row.At.IsZero() {
			at = row.At.Unix()
		}
		out.Sessions = append(out.Sessions, contract.PastSession{ID: row.ID, Title: row.Title, At: at, Live: row.Live})
	}
	return out, nil
}

// ResumeOwnedAssistant imports the selected conversation and keeps its role.
func (s *Service) ResumeOwnedAssistant(ctx context.Context, place projects.Place, conversation, persona, assistant string) (contract.PlaceResumed, error) {
	h := s.OwnedHost(session.Assistant(assistant))
	if h == nil {
		return contract.PlaceResumed{}, ownedAntigravityUnavailable()
	}
	if persona != "" {
		original, _, found, err := squadstore.NewLaunch(s.runtime.Store.DB()).SquadSnapshotForConversation(ctx, conversation)
		var snapshot struct {
			DefinitionID string `json:"definition_id"`
		}
		if err != nil || !found || json.Unmarshal(original, &snapshot) != nil ||
			(snapshot.DefinitionID != persona && snapshot.DefinitionID != "clawdline.persona."+persona) {
			return contract.PlaceResumed{}, app.StartRefusal{Status: http.StatusConflict, Code: "snapshot_persona_conflict", Message: "A resumed conversation keeps its original role snapshot.", App: ownedLabel(assistant)}
		}
	}
	row, err := h.Import(ctx, place.Path, conversation)
	if err != nil {
		return contract.PlaceResumed{}, app.StartRefusal{Status: http.StatusConflict, Code: "provider_resume_failed", Message: err.Error(), App: ownedLabel(assistant)}
	}
	return contract.PlaceResumed{OK: true, ID: row.ID, Backend: contract.BackendOwned, Assistant: assistant, Persona: row.Persona, Place: place.ID, CWD: place.Path, Session: conversation, At: time.Now().Unix()}, nil
}
