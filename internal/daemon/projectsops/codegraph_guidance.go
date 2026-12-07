package projectsops

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/codegraphguidance"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func guidanceConversation(item session.Session) string {
	if item.ConversationID == "" {
		return ""
	}
	return string(item.Assistant) + ":" + item.ConversationID
}
func guidanceWire(item session.Session, g store.CodegraphGuidance) *contract.CodegraphGuidance {
	return &contract.CodegraphGuidance{Conversation: item.ConversationID, Enabled: g.Enabled, Revision: g.Revision, Version: g.Version, State: g.State, Source: g.Source}
}
func (s *Service) guidanceDefault(ctx context.Context, item session.Session) store.CodegraphGuidance {
	var info contract.SessionInfo
	s.runtime.FillWorkflowInfo(ctx, item, &info)
	if info.Workflow != nil && info.Workflow.State == "unavailable" {
		return store.CodegraphGuidance{State: "unavailable"}
	}
	if info.Workflow != nil && info.Workflow.CodegraphEnabled != nil && *info.Workflow.CodegraphEnabled {
		return store.CodegraphGuidance{Enabled: true, Version: codegraphguidance.Version(), Language: "en", State: "launch", Source: "launch"}
	}
	return store.CodegraphGuidance{Version: codegraphguidance.Version(), Language: "en", State: "off", Source: "session"}
}
func (s *Service) FillCodegraphGuidance(ctx context.Context, item session.Session, info *contract.SessionInfo) {
	if s.runtime.Store == nil || guidanceConversation(item) == "" {
		return
	}
	g, found, err := sessionstore.New(s.runtime.Store.DB()).CodegraphGuidance(ctx, guidanceConversation(item))
	if err != nil {
		info.CodegraphGuidance = &contract.CodegraphGuidance{Conversation: item.ConversationID, State: "unavailable"}
		return
	}
	if !found {
		g = s.guidanceDefault(ctx, item)
	}
	info.CodegraphGuidance = guidanceWire(item, g)
}
func (s *Service) ConfigureCodegraphGuidance(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	if r.Header.Get("Idempotency-Key") == "" {
		httptransport.WriteRefusal(w, 400, "idempotency_key_required", "This preference needs an Idempotency-Key.")
		return
	}
	var body contract.CodegraphGuidanceRequest
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 5 || (body.Language != "en" && body.Language != "zh-Hant") || body.Conversation == "" || body.Revision < 0 {
		httptransport.WriteRefusal(w, 400, "bad_request", "A CodeGraph preference needs the current conversation, revision, enabled, again and language.")
		return
	}
	for _, name := range []string{"conversation", "revision", "enabled", "again", "language"} {
		if value, ok := fields[name]; !ok || string(value) == "null" {
			httptransport.WriteRefusal(w, 400, "bad_request", "The CodeGraph preference is incomplete.")
			return
		}
	}
	if s.runtime.Store == nil {
		httptransport.WriteRefusal(w, 503, "store_unavailable", "The conversation preference could not be stored; nothing was changed.")
		return
	}
	item, err := s.runtime.FindSession(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if item.ConversationID != body.Conversation || guidanceConversation(item) == "" {
		httptransport.WriteRefusal(w, 409, "conversation_moved", "The Session now names a different conversation; refresh before changing its preference.")
		return
	}
	if !s.runtime.AdmitPinnedTarget(w, r, id) {
		return
	}
	if body.Enabled && !s.codegraphEnabled() {
		httptransport.WriteRefusal(w, 403, "codegraph_disabled", "Enable CodeGraph in this machine's integration settings to use the guidance.")
		return
	}
	previous := store.CodegraphGuidance{}
	if body.Revision == 0 {
		previous = s.guidanceDefault(ctx, item)
		if previous.State == "unavailable" {
			httptransport.WriteRefusal(w, 503, "store_unavailable", "The original launch context could not be verified; nothing was changed.")
			return
		}
	}
	g, err := sessionstore.New(s.runtime.Store.DB()).ConfigureCodegraphGuidance(ctx, guidanceConversation(item), body.Revision, body.Enabled, body.Again || previous.Enabled, codegraphguidance.Version(), body.Language, false)
	if errors.Is(err, store.ErrCodegraphGuidanceChanged) {
		httptransport.WriteRefusal(w, 409, "codegraph_guidance_changed", "Another browser changed this preference; refresh before choosing again.")
		return
	}
	if err != nil {
		httptransport.WriteRefusal(w, 503, "store_unavailable", "The conversation preference could not be stored; nothing was changed.")
		return
	}
	httptransport.WriteJSON(w, guidanceWire(item, g))
}

// PrepareCodegraphSend is only called by a person's receipted HTTP send. Broker
// notices, peer messages and background jobs never acquire these instructions.
func (s *Service) PrepareCodegraphSend(ctx context.Context, id, expected, text string) (string, func(error), error) {
	noop := func(error) {}
	if s.runtime.Store == nil {
		return "", noop, nil
	}
	item, err := s.runtime.FindSession(ctx, id)
	if err != nil {
		return "", noop, err
	}
	if expected != "" && item.ConversationID != expected {
		return "", noop, app.Refusal{Code: "conversation_moved", Detail: "The Session now names a different conversation; refresh before sending.", Cause: terminal.Unsent{Why: "conversation changed"}}
	}
	conversation := guidanceConversation(item)
	if conversation == "" || strings.HasPrefix(strings.TrimSpace(text), "/") {
		return "", noop, nil
	}
	g, found, err := sessionstore.New(s.runtime.Store.DB()).CodegraphGuidance(ctx, conversation)
	if err != nil {
		return "", noop, app.Refusal{Code: "store_unavailable", Detail: "The conversation preference could not be read; nothing was typed."}
	}
	if !found {
		g = s.guidanceDefault(ctx, item)
		if g.State == "unavailable" {
			return "", noop, app.Refusal{Code: "store_unavailable", Detail: "The original launch context could not be verified; nothing was typed."}
		}
		if g.Enabled {
			_, err = sessionstore.New(s.runtime.Store.DB()).ConfigureCodegraphGuidance(ctx, conversation, 0, true, false, g.Version, "en", true)
			if err != nil {
				return "", noop, err
			}
		} else {
			return "", noop, nil
		}
	}
	if g.Enabled && !s.codegraphEnabled() {
		return "", noop, nil
	}
	g, claimed, err := sessionstore.New(s.runtime.Store.DB()).ClaimCodegraphGuidance(ctx, conversation)
	if err != nil {
		return "", noop, app.Refusal{Code: "store_unavailable", Detail: "The conversation preference could not be claimed; nothing was typed."}
	}
	if !claimed {
		return "", noop, nil
	}
	suffix := codegraphguidance.Text(g.Language, g.Enabled)
	finish := func(sendErr error) {
		state := "provided"
		if sendErr != nil {
			state = "unknown"
			var unsent terminal.Unsent
			var busy lane.Busy
			var effectBusy terminal.EffectBusy
			if errors.As(sendErr, &unsent) || errors.As(sendErr, &busy) || errors.As(sendErr, &effectBusy) {
				state = "pending"
			}
		}
		// A lost client/deadline cannot discard the result of an already typed send.
		final := context.WithoutCancel(ctx)
		if err := sessionstore.New(s.runtime.Store.DB()).FinishCodegraphGuidance(final, conversation, g.Revision, state); err != nil {
			log.Printf("codegraph guidance receipt: %v", err)
		}
	}
	return suffix, finish, nil
}
