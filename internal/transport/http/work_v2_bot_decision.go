package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// A Bot chat has no run: nobody types into it through the send route, so
// `clawdline item add` from a Bot found no message to relay and answered
// no_run. What a Bot chat does have is the person's answer to its own
// ask_person question card, pressed or typed on the console's answer route,
// which no Bot tool can write. POST /v1/work/v2/agent/items with
// {"via":{"decision":"<card id>"}} rests the item on that answer. The daemon
// finds the card itself, in this machine's Bot chats, and admits it only when
// it is an ask_person question of that Bot's own, the person answered it in
// the last day, and session_id is the current native session of the Bot chat
// that asked it (pa.CheckDecisionAuthority). The item arrives unassigned and
// records the card as its source. The lead Bot names a Project on this
// machine. Other Bots need bot_decision_items enabled and use their own Project.

// decisionAuthorityByServer holds a test's stand-in for the Bot host lookup.
var decisionAuthorityByServer sync.Map // *Server -> decisionAuthorityFunc

type decisionAuthorityFunc func(ctx context.Context, conversation, offerID string) (pa.DecisionAuthority, error)

func (s *Server) decisionAuthority(ctx context.Context, conversation, offerID string) (pa.DecisionAuthority, error) {
	if f, ok := decisionAuthorityByServer.Load(s); ok {
		return f.(decisionAuthorityFunc)(ctx, conversation, offerID)
	}
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		// The Bot host has not started, or has stopped: whether the card
		// exists is unknown, which is a retry (store_unavailable), not a
		// refusal telling the Bot to ask the person again.
		return pa.DecisionAuthority{}, errBotHostUnavailable
	}
	return h.DecisionAuthority(ctx, conversation, offerID, decisionAnswerAgeLimit)
}

var errBotHostUnavailable = errors.New("the Bot host is not running")

// decisionAnswerAgeLimit is how long the person's answer to a question card
// backs a Board item: as long as a person's message does (work.RelayWindow),
// registered as run.decision_answer_age.
const decisionAnswerAgeLimit = work.RelayWindow

// decisionRefusals are the typed answers to a card that does not authorize
// the write.
var decisionRefusals = map[string]string{
	pa.DecisionUnknown: "No Bot on this machine asked a question card with that id; nothing was created. " +
		"Ask the person with ask_person, and name the card once they answer it.",
	pa.DecisionUnanswered: "The person has not answered that question card; nothing was created. " +
		"Wait for their answer, or file a proposal with `clawdline item propose`.",
	pa.DecisionNotThePersons: "That card carries another Bot's question, and its answer went to that Bot; nothing was created.",
	pa.DecisionOtherConversation: "That question card belongs to another Bot chat, or to an earlier session of this one; nothing was created. " +
		"Only the Bot chat that asked it, in its current session, creates items on its answer.",
	pa.DecisionExpired: "The person answered that question card more than a day ago; nothing was created. Ask again.",
}

// botDecisionItems is the person's setting for ordinary Project Bots.
// An unreadable settings file leaves it off.
func (s *Server) botDecisionItems() bool {
	values, err := s.settingsFile().Read()
	return err == nil && values.BotDecisionItems()
}

// decisionItemRequest is what of a create body the card path reads besides
// the item itself.
type decisionItemRequest struct {
	decision, run, conversation, project string
	assigned                             bool
}

func (s *Server) agentCreateDecisionItem(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, refuse func(error),
	req decisionItemRequest, n app.NewSessionItemV2) {
	if strings.TrimSpace(req.run) != "" {
		refuse(&app.WorkError{Status: http.StatusUnprocessableEntity, Code: "via_ambiguous",
			Message: "Name either a run or a question card, not both; nothing was created."})
		return
	}
	if req.assigned {
		refuse(&app.WorkError{Status: http.StatusUnprocessableEntity, Code: "invalid_assignment",
			Message: "An item a Bot creates on a question card's answer arrives unassigned, for Atlas or the person to assign; nothing was created."})
		return
	}
	conversation := strings.TrimSpace(req.conversation)
	auth, err := s.decisionAuthority(r.Context(), conversation, strings.TrimSpace(req.decision))
	if err != nil {
		var refused *pa.DecisionRefusal
		if errors.As(err, &refused) {
			refuse(&app.WorkError{Status: http.StatusForbidden, Code: refused.Code, Message: decisionRefusals[refused.Code]})
			return
		}
		refuse(&app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "The Bot's question cards could not be read; nothing was created. Retry."})
		return
	}
	if !auth.Lead && !s.botDecisionItems() {
		refuse(&app.WorkError{Status: http.StatusForbidden, Code: "bot_decision_items_disabled",
			Message: "Board items from this Bot's question cards are off. Ask the person to enable them in Settings → Workflow, or file a proposal with `clawdline item propose`."})
		return
	}
	defaultProject, projectHint := auth.CanonicalID, workV2ProjectNotFound
	if auth.Lead {
		defaultProject = ""
		projectHint = "The lead Bot must specify the destination Project with --project. Use an id from `clawdline project list` or the Project's directory."
	}
	catalog := s.workV2Projects(r.Context())
	project, ok := catalog.resolve(req.project, defaultProject)
	if !ok {
		code := "project_not_found"
		if auth.Lead && strings.TrimSpace(req.project) == "" {
			code = "project_required"
		}
		refuse(&app.WorkError{Status: http.StatusUnprocessableEntity, Code: code, Message: projectHint})
		return
	}
	// Ordinary Bots are confined to their own Project even for Plans, which
	// CreateFromSession also accepts from Sessions working elsewhere.
	if !auth.Lead && project.Path != auth.CanonicalID {
		refuse(&app.WorkError{Status: http.StatusConflict, Code: "project_mismatch",
			Message: "That question card's Bot works in another Project; nothing was created. " +
				"A Bot creates Board items only in its own Project."})
		return
	}
	n.Run = work.Run{ID: auth.OfferID, Session: conversation, Principal: "bot_decision:" + auth.BotID,
		At: auth.AnsweredAt, Excerpt: app.RunExcerptOf(auth.Answer)}
	n.SessionID, n.SessionProject = conversation, auth.CanonicalID
	n.Decision, n.BotID, n.LeadBotDecision = auth.OfferID, auth.BotID, auth.Lead
	n.ProjectID, n.ProjectPath = project.ID, project.Path
	var answer []byte
	_, err = s.workV2().CreateFromSession(r.Context(), n, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer, _ = json.Marshal(map[string]any{"ok": true, "assigned": false,
			"assignment_state": "not_requested", "item": s.workV2ItemOf(catalog, v)})
		return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
	})
	if err != nil {
		refuse(err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}
