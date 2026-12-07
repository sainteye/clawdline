package sessionfeatures

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const (
	// One sentence, not a document. Five minutes of speech is comfortably below it.
	intentLimit = 4 << 10
	// One model turn running and one waiting; the third is told to retry.
	intentQueueLimit = 2
	// A stopped CLI cannot hold the queue forever.
	intentTimeLimit = 30 * time.Second
	// One hosted request can wait behind one admitted turn, run both of its
	// own attempts, and still receive the answer across the relay.
	intentCloudWaitLimit = 130 * time.Second
)

func (s *Service) intentRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Planning a sentence is a POST.")
		return
	}
	if !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "That body could not be read.")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	k := store.ReceiptKey{Scope: "intent", Actor: httptransport.ActorOf(r), Key: key}
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, k, httptransport.RequestDigest(raw), func(status int) bool {
		return status < 500 && status != http.StatusTooManyRequests
	}, func(w http.ResponseWriter) { s.planSentence(w, r) })
}

func (s *Service) planSentence(w http.ResponseWriter, r *http.Request) {
	var body contract.IntentRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "That needs text: what the person said.")
		return
	}
	limit := int(httptransport.CapacityLimit(capacity.IntentRequestBytes))
	if len([]byte(body.Text)) > limit {
		httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request",
			fmt.Sprintf("That was %d bytes and the limit is %d. This plans a sentence, not a document.", len([]byte(body.Text)), limit))
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "That text was empty.")
		return
	}
	if !s.enterIntent() {
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy", "This machine is already working out two of these. Try again in a moment.")
		return
	}
	defer s.leaveIntent()
	// Two requests may be admitted (one turn and one waiter), but running two
	// local model CLIs at once makes both slower and spends quota concurrently.
	s.intentRun.Lock()
	defer s.intentRun.Unlock()

	places, assistants := s.inputsForIntent(r.Context())
	started := time.Now()
	draft, err := s.planner()(r.Context(), text, places, assistants)
	ms := time.Since(started).Milliseconds()
	device := httptransport.ActorOf(r)
	if errors.Is(err, planner.ErrNoPlanner) {
		log.Printf("audit intent.plan device=%s ms=%d ok=0 why=no_planner", device, ms)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "no_planner", "This machine has neither claude nor codex on it, so there is nothing here to work out what you meant with.")
		return
	}
	if err != nil {
		log.Printf("audit intent.plan device=%s ms=%d ok=0 why=failed", device, ms)
		httptransport.WriteRefusal(w, http.StatusBadGateway, "plan_failed", "The planner did not come back with anything usable. Try saying it again, or fill the draft by hand.")
		return
	}
	place := "none"
	if draft.PlaceID != nil {
		place = *draft.PlaceID
	}
	log.Printf("audit intent.plan device=%s ms=%d place=%s assistant=%s confidence=%.2f ok=1",
		device, ms, place, draft.Assistant, draft.Confidence)
	httptransport.WriteJSON(w, contract.IntentResult{Draft: draft, Ms: ms})
}

func (s *Service) planner() func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error) {
	if s.planIntent != nil {
		return s.planIntent
	}
	p := planner.New()
	return p.Draft
}

func (s *Service) inputsForIntent(ctx context.Context) ([]planner.Place, []string) {
	if s.intentContext != nil {
		return s.intentContext(ctx)
	}
	var rows []projects.Place
	if s.runtime.IntentPlaces != nil {
		rows = s.runtime.IntentPlaces(ctx)
	}
	places := make([]planner.Place, 0, len(rows))
	for _, row := range rows {
		places = append(places, planner.Place{ID: row.ID, Label: row.Label, Path: row.Path})
	}
	assistants := []string{}
	if available := s.runtime.AvailableAssistants; available != nil {
		for _, assistant := range available() {
			assistants = append(assistants, assistant.ID)
		}
	}
	return places, assistants
}

func (s *Service) enterIntent() bool {
	s.intentMu.Lock()
	defer s.intentMu.Unlock()
	if int64(s.intentQueued) >= httptransport.CapacityLimit(capacity.IntentPlannerQueue) {
		return false
	}
	s.intentQueued++
	return true
}

func (s *Service) leaveIntent() {
	s.intentMu.Lock()
	s.intentQueued--
	s.intentMu.Unlock()
}

// RunIntent runs fn in this machine's small-turn slot, serialized with the
// other intent turns. It answers false, without running fn, when the queue is full.
func (s *Service) RunIntent(fn func()) bool {
	if !s.enterIntent() {
		return false
	}
	defer s.leaveIntent()
	s.intentRun.Lock()
	defer s.intentRun.Unlock()
	fn()
	return true
}

// RoleDrafter is the configured role drafter; nil means a default planner.
func (s *Service) RoleDrafter() func(context.Context, string, string) (planner.RoleDraft, error) {
	return s.draftRole
}
