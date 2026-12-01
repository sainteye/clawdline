package http

import (
	"errors"
	"net/http"
	"strings"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	br "github.com/sainteye/clawdline/internal/domain/botrequest"
)

// Bot request cards (docs/bot-request-cards.md §8.3), the person's side and
// the console's read:
//
//	GET  /v1/bot-request/cards?bot=&project=&state=&cursor=   most recently updated first
//	GET  /v1/bot-request/cards/<id>                           one card, its history and progress
//	POST /v1/bot-request/cards/<id>/handoff                   {"expected_version","to_bot","role","note"}
//	POST /v1/bot-request/cards/<id>/check                     {"expected_version","entries":[{"label","state","note"}]}
//	POST /v1/bot-request/cards/<id>/complete|cancel|reopen    {"expected_version","reason"}
//
// Every POST is the person's, from a device that may send, and carries an
// Idempotency-Key: a retry answers the card as it stands and writes nothing.
// Refusals carry the card's typed code (bot_request_*) and, on a version
// conflict, the current version. The Bots' own routes are not here yet.

// The wire shapes are generated from api/v1/bot-request.schema.json, so the
// console's TypeScript and these handlers cannot drift apart.
type (
	BotRequestView    = contract.BotRequestView
	BotRequestPage    = contract.BotRequestPage
	botRequestRefusal = contract.BotRequestRefusal
)

func botRequestTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func botRequestView(c br.Card, events []store.BotRequestEvent) BotRequestView {
	done, total := c.Progress()
	v := BotRequestView{
		ID: c.ID, ProjectID: c.ProjectID, ProjectPath: c.ProjectPath, Kind: c.Kind, Title: c.Title, Description: c.Description,
		CreatedBy: c.CreatedBy, Baton: contract.BotRequestBaton{Role: c.Baton.Role, Bot: c.Baton.Bot}, Chain: append([]string{}, c.Chain...),
		BoardItemID: c.BoardItemID, State: c.State, Waiting: c.Waiting, MergedInto: c.MergedInto, SplitFrom: c.SplitFrom,
		Cycle: c.Cycle, Version: c.Version, CreatedAt: botRequestTime(c.CreatedAt), UpdatedAt: botRequestTime(c.UpdatedAt),
		ClosedAt: botRequestTime(c.ClosedAt), Done: int64(done), Total: int64(total), ProgressState: c.ProgressState(),
		Authority: []contract.BotRequestAuthority{}, Checklist: []contract.BotRequestEntry{},
	}
	for _, a := range c.Authorities {
		v.Authority = append(v.Authority, contract.BotRequestAuthority{Bot: a.Bot, ConversationID: a.ConversationID, TurnID: a.TurnID, MessageID: a.MessageID})
	}
	for _, e := range c.Checklist {
		v.Checklist = append(v.Checklist, contract.BotRequestEntry{Key: e.Key, Label: e.Label, State: e.State, Note: e.Note, ReportedBy: e.ReportedBy, ReportedAt: botRequestTime(e.ReportedAt)})
	}
	for _, x := range c.Verdicts {
		v.Verdicts = append(v.Verdicts, contract.BotRequestVerdict{ID: x.ID, Commit: x.Commit, Verdict: x.Verdict, Text: x.Text, ReviewerBot: x.ReviewerBot, At: botRequestTime(x.At)})
	}
	for _, e := range events {
		v.Events = append(v.Events, contract.BotRequestEvent{ID: e.ID, Kind: e.Kind, Actor: e.Actor, Detail: e.Detail, Version: e.Version, At: botRequestTime(e.At)})
	}
	return v
}

func (s *Server) botRequestRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(routePath(r), "/v1/bot-request/"), "/")
	parts := strings.Split(rest, "/")
	switch {
	case rest == "cards" && r.Method == http.MethodGet:
		s.botRequestList(w, r)
	case len(parts) == 2 && parts[0] == "cards" && r.Method == http.MethodGet:
		s.botRequestRead(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "cards" && r.Method == http.MethodPost:
		s.botRequestPersonWrite(w, r, parts[1], parts[2])
	default:
		writeRefusal(w, http.StatusNotFound, "not_found", "No such Bot request card route.")
	}
}

func (s *Server) botRequestList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	switch state {
	case "", br.StateOpen, br.StateDone, br.StateCancelled, br.StateMerged:
	default:
		writeRawRefusal(w, http.StatusBadRequest, br.CodeInvalid, "state")
		return
	}
	cards, next, err := s.store.BotRequestCards(r.Context(), store.BotRequestFilter{Bot: q.Get("bot"), ProjectID: q.Get("project"), State: state}, q.Get("cursor"), br.MaxPageRows)
	if err != nil {
		s.writeBotRequestError(w, err)
		return
	}
	page := BotRequestPage{Cards: make([]BotRequestView, 0, len(cards)), NextCursor: next}
	for _, c := range cards {
		page.Cards = append(page.Cards, botRequestView(c, nil))
	}
	s.markStalledBotRequests(r, page.Cards)
	writeJSON(w, page)
}

func (s *Server) botRequestRead(w http.ResponseWriter, r *http.Request, id string) {
	c, err := s.store.BotRequestCard(r.Context(), id)
	if err != nil {
		s.writeBotRequestError(w, err)
		return
	}
	events, err := s.store.BotRequestEvents(r.Context(), id)
	if err != nil {
		s.writeBotRequestError(w, err)
		return
	}
	view := []BotRequestView{botRequestView(c, events)}
	s.markStalledBotRequests(r, view)
	writeJSON(w, view[0])
}

// markStalledBotRequests turns the light of each open card nobody is working
// on into stalled, from its holder's turns and work. Without the Bots host,
// or when that read fails, the cards keep the light the card alone gives:
// stalled is claimed only on evidence.
func (s *Server) markStalledBotRequests(r *http.Request, views []BotRequestView) {
	var holds []featurestore.BotRequestHold
	for _, v := range views {
		if v.State == br.StateOpen && v.ProgressState == br.ProgressInProgress && v.Baton.Bot != "" {
			holds = append(holds, featurestore.BotRequestHold{CardID: v.ID, Bot: v.Baton.Bot})
		}
	}
	if len(holds) == 0 {
		return
	}
	s.projectAssistants.mu.RLock()
	host := s.projectAssistants.host
	s.projectAssistants.mu.RUnlock()
	if host == nil {
		return
	}
	stalls, err := host.BotRequestStalls(r.Context(), holds)
	if err != nil {
		return
	}
	for i := range views {
		if reason := stalls[views[i].ID]; reason != "" {
			views[i].ProgressState, views[i].StalledReason = br.ProgressStalled, reason
		}
	}
}

type botRequestPersonBody struct {
	// IdempotencyKey repeats the header when the body comes over Cloud as
	// project-assistants.bot-request-write; it must name the same key.
	IdempotencyKey  string    `json:"idempotency_key,omitempty"`
	ExpectedVersion int64     `json:"expected_version"`
	ToBot           string    `json:"to_bot,omitempty"`
	Role            string    `json:"role,omitempty"`
	Note            string    `json:"note,omitempty"`
	Reason          string    `json:"reason,omitempty"`
	Entries         []br.Mark `json:"entries,omitempty"`
}

func (s *Server) botRequestPersonWrite(w http.ResponseWriter, r *http.Request, id, action string) {
	if _, ok := requirePersonWorkV2(w, r); !ok {
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		writeRawRefusal(w, http.StatusBadRequest, br.CodeInvalid, "idempotency_key")
		return
	}
	var body botRequestPersonBody
	if _, ok := readWorkV2Body(w, r, &body); !ok {
		return
	}
	if body.IdempotencyKey != "" && body.IdempotencyKey != key {
		writeRawRefusal(w, http.StatusBadRequest, br.CodeInvalid, "idempotency_key")
		return
	}
	if body.ExpectedVersion <= 0 {
		writeRawRefusal(w, http.StatusBadRequest, br.CodeInvalid, "expected_version")
		return
	}
	person := br.Actor{Person: true}
	now := time.Now()
	var apply func(*br.Card) ([]br.Event, error)
	switch action {
	case "handoff":
		apply = func(c *br.Card) ([]br.Event, error) {
			if err := c.Handoff(person, body.ToBot, body.Role, body.Note); err != nil {
				return nil, err
			}
			return []br.Event{{Kind: br.EventHanded, Detail: body.Note}}, nil
		}
	case "check":
		apply = func(c *br.Card) ([]br.Event, error) {
			return c.CheckEvents(person, body.Entries, now)
		}
	case "complete", "cancel", "reopen":
		kind := map[string]string{"complete": br.EventDone, "cancel": br.EventCancelled, "reopen": br.EventReopened}[action]
		apply = func(c *br.Card) ([]br.Event, error) {
			var changed bool
			var err error
			switch action {
			case "complete":
				changed, err = c.Done(person, now)
			case "cancel":
				changed, err = c.Cancel(person, now)
			default:
				changed, err = c.Reopen(person)
			}
			if err != nil || !changed {
				return nil, err
			}
			return []br.Event{{Kind: kind, Detail: body.Reason}}, nil
		}
	default:
		writeRefusal(w, http.StatusNotFound, "not_found", "No such Bot request card route.")
		return
	}
	res, err := s.store.UpdateBotRequest(r.Context(), store.BotRequestWrite{
		CardID: id, Expected: body.ExpectedVersion, Actor: person, Key: "http/" + key, Now: now, Apply: apply,
	})
	if err != nil {
		s.writeBotRequestError(w, err)
		return
	}
	events, err := s.store.BotRequestEvents(r.Context(), id)
	if err != nil {
		s.writeBotRequestError(w, err)
		return
	}
	view := []BotRequestView{botRequestView(res.Card, events)}
	s.markStalledBotRequests(r, view)
	writeJSON(w, contract.BotRequestWriteResult{Card: view[0], Changed: res.Changed, Replayed: res.Replayed})
}

func (s *Server) writeBotRequestError(w http.ResponseWriter, err error) {
	var ref *br.Refusal
	switch {
	case errors.As(err, &ref):
		status := http.StatusBadRequest
		switch ref.Code {
		case br.CodeForbidden, br.CodeNoAuthority, br.CodeHandoffScope:
			status = http.StatusForbidden
		case br.CodeVersionConflict, br.CodeChecklistOpen, br.CodeClosed, br.CodeAlreadyMerged:
			status = http.StatusConflict
		case br.CodeNotFound:
			status = http.StatusNotFound
		}
		markRefusalCode(w, ref.Code)
		markRefusalRule(w, ref.Field)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		writeJSON(w, botRequestRefusal{Error: ref.Code, Detail: ref.Field, Version: ref.Version})
	case errors.Is(err, store.ErrNoBotRequest):
		writeRawRefusal(w, http.StatusNotFound, br.CodeNotFound, "card")
	default:
		// Could not check: never a success-shaped answer.
		writeRawRefusal(w, http.StatusServiceUnavailable, "bot_request_unavailable", err.Error())
	}
}
