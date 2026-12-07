package workv2

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// One deliberately requested classifier turn reads the closed persona
// catalog and the part of the Board item that fits beside it.
const personaSuggestionContextLimit = 16 << 10

// workV2PersonaSuggestion is POST /v1/work/v2/items/<id>/persona-suggestion.
// Merely opening, reading or rendering an item cannot enter this path. The
// explicit POST is the person's request to use the configured provider.
func (s *workCore) workV2PersonaSuggestion(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "An AI role suggestion is requested with POST.")
		return
	}
	actor, ok := daemonports.RequirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body contract.PersonaSuggestionRequest
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}

	provider := httptransport.NarrativeProvider(r)
	view, err := s.workV2().Item(r.Context(), id)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	if body.ExpectedVersion != view.Item.Version {
		httptransport.WriteRefusal(w, http.StatusConflict, "version_conflict", "The item changed; reread it before asking AI to classify it.")
		return
	}
	request, err := personaSuggestionRequest(view.Item)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "persona_catalog_unavailable",
			"The role catalog does not fit inside one bounded classification turn, so no model turn was started.")
		return
	}
	k, ok := daemonports.WorkKey(w, r, actor)
	if !ok {
		return
	}
	digest := httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), raw)
	// 429 has not started a turn and 501 means there is no installed provider;
	// either may succeed on a later retry. Once a provider ran, its success or
	// failure is filed so a lost response cannot spend a second turn.
	s.runtime.Receipted(w, r, k, digest, func(status int) bool {
		return status != http.StatusTooManyRequests && status != http.StatusNotImplemented
	}, func(w http.ResponseWriter) {
		s.runPersonaSuggestion(w, r, id, body.ExpectedVersion, provider, request)
	})
}

func (s *workCore) runPersonaSuggestion(w http.ResponseWriter, r *http.Request, id string, version int64,
	provider string, request planner.PersonaRequest) {
	if !s.runtime.RunIntent(func() { s.suggestPersonaForVersion(w, r, id, version, provider, request) }) {
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy",
			"This machine is already using both small-turn slots. Try again in a moment.")
		return
	}
}

func (s *workCore) suggestPersonaForVersion(w http.ResponseWriter, r *http.Request, id string, version int64, provider string, request planner.PersonaRequest) {

	started := time.Now()
	turn, cancel := context.WithTimeout(r.Context(), time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds))*time.Second)
	suggest := s.runtime.SuggestPersona
	if suggest == nil {
		p := planner.New()
		p.Timeout = time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds)) * time.Second
		suggest = p.SuggestPersona
	}
	suggestion, err := suggest(turn, request, provider)
	cancel()
	if err == nil && !validPersonaSuggestion(suggestion, request.Candidates) {
		err = errors.New("persona suggester returned a result outside the closed catalog")
	}
	ms := time.Since(started).Milliseconds()
	device := httptransport.AccessOf(r).Verdict().Device
	switch {
	case errors.Is(err, planner.ErrNoPlanner):
		log.Printf("audit work.persona_suggestion device=%s provider=%s ms=%d ok=0 why=no_planner", device, provider, ms)
		httptransport.WriteRefusal(w, http.StatusNotImplemented, "no_persona_suggester",
			"The configured AI provider is not installed on this machine.")
		return
	case errors.Is(err, planner.ErrOutOfQuota):
		log.Printf("audit work.persona_suggestion device=%s provider=%s ms=%d ok=0 why=out_of_quota", device, provider, ms)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "persona_suggester_out_of_quota",
			"The configured AI provider has no usage left. The current role choice was not changed.")
		return
	case err != nil:
		log.Printf("audit work.persona_suggestion device=%s provider=%s ms=%d ok=0 why=failed", device, provider, ms)
		httptransport.WriteRefusal(w, http.StatusBadGateway, "persona_suggestion_failed",
			"The AI provider did not return a role from this machine's catalog. The current role choice was not changed.")
		return
	}

	// The turn classified exactly one version. If the person edited the item
	// while it ran, its answer is not silently applied to the newer words.
	latest, latestErr := s.workV2().Item(r.Context(), id)
	if latestErr != nil || latest.Item.Version != version {
		log.Printf("audit work.persona_suggestion device=%s provider=%s ms=%d ok=0 why=version_changed", device, provider, ms)
		httptransport.WriteRefusal(w, http.StatusConflict, "version_conflict",
			"The item changed while AI was classifying it. The current role choice was not changed.")
		return
	}
	outcome := contract.PersonaSuggestionOutcome(suggestion.Outcome)
	log.Printf("audit work.persona_suggestion device=%s provider=%s ms=%d outcome=%s ok=1", device, provider, ms, outcome)
	httptransport.WriteJSON(w, contract.PersonaSuggestionReply{OK: true, Outcome: outcome,
		PersonaID: suggestion.PersonaID, Provider: provider})
}

func validPersonaSuggestion(suggestion planner.PersonaSuggestion, candidates []planner.PersonaCandidate) bool {
	if suggestion.Outcome == "ambiguous" {
		return suggestion.PersonaID == ""
	}
	if suggestion.Outcome != "recommend" || suggestion.PersonaID == "" {
		return false
	}
	for _, candidate := range candidates {
		if candidate.ID == suggestion.PersonaID {
			return true
		}
	}
	return false
}

func personaSuggestionRequest(item work.ItemV2) (planner.PersonaRequest, error) {
	candidates := make([]planner.PersonaCandidate, 0, len(persona.All()))
	for _, p := range persona.All() {
		candidates = append(candidates, planner.PersonaCandidate{ID: p.ID, Name: p.Name.En, Summary: p.Summary.En})
	}
	request := planner.PersonaRequest{Kind: string(item.Kind), Title: item.Title,
		Description: item.Description, Candidates: candidates}
	limit := int(httptransport.CapacityLimit(capacity.PersonaSuggestionContextBytes))
	for {
		raw, err := json.Marshal(request)
		if err != nil {
			return planner.PersonaRequest{}, err
		}
		if len(raw) <= limit {
			return request, nil
		}
		if request.Description == "" {
			return planner.PersonaRequest{}, errors.New("persona catalog exceeds suggestion context")
		}
		next := len(request.Description) - (len(raw) - limit) - 16
		if next < 0 {
			next = 0
		}
		request.Description = daemonports.CapBytes(request.Description, next)
	}
}
