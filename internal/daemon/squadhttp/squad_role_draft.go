package squadhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// squadRoleDraft spends one explicit, tool-less assistant turn and returns
// editable text. It never writes to the catalog.
func (s *Service) squadRoleDraft(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A role draft is requested with POST.")
		return
	}
	key, ok := squadWriteDoor(w, r)
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, httptransport.CapacityLimit(capacity.IntentRequestBytes)+128))
	if err != nil || len(raw) > int(httptransport.CapacityLimit(capacity.IntentRequestBytes))+127 {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "The role description is too long.")
		return
	}
	var request struct {
		Description string `json:"description"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF ||
		strings.TrimSpace(request.Description) == "" || len(request.Description) > int(httptransport.CapacityLimit(capacity.IntentRequestBytes)) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Describe the role in one bounded text field.")
		return
	}
	provider := httptransport.NarrativeProvider(r)
	receipt := domainreceipt.Key{Scope: "squad-role-draft", Actor: httptransport.ActorOf(r), Key: key}
	s.receipted(w, r, receipt, httptransport.RequestDigest(raw), func(status int) bool {
		return status != http.StatusTooManyRequests && status != http.StatusNotImplemented
	}, func(w http.ResponseWriter) {
		if !s.runIntent(func() { s.draftTurn(w, r, request.Description, provider) }) {
			httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy", "This machine is already using both small-turn slots.")
		}
	})
}

func (s *Service) draftTurn(w http.ResponseWriter, r *http.Request, description, provider string) {
	turn, cancel := context.WithTimeout(r.Context(), time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds))*time.Second)
	defer cancel()
	drafter := s.roleDrafter()
	if drafter == nil {
		p := planner.New()
		p.Timeout = time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds)) * time.Second
		drafter = p.DraftRole
	}
	started := time.Now()
	draft, err := drafter(turn, description, provider)
	if err != nil {
		log.Printf("audit squad.role_draft provider=%s ms=%d ok=0", provider, time.Since(started).Milliseconds())
		switch {
		case errors.Is(err, planner.ErrNoPlanner):
			httptransport.WriteRefusal(w, http.StatusNotImplemented, "no_role_drafter", "The configured AI provider is not installed on this machine.")
		case errors.Is(err, planner.ErrOutOfQuota):
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "role_drafter_out_of_quota", "The configured AI provider has no usage left.")
		default:
			httptransport.WriteRefusal(w, http.StatusBadGateway, "role_draft_failed", "The AI provider did not return a usable role draft.")
		}
		return
	}
	log.Printf("audit squad.role_draft provider=%s ms=%d ok=1", provider, time.Since(started).Milliseconds())
	httptransport.WriteJSON(w, draft)
}
