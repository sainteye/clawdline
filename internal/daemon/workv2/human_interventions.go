package workv2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	workwire "github.com/sainteye/clawdline/internal/transport/http/workv2"
)

const conversationPrefix = "conversation:"

type humanInterventionWire struct {
	ID                 string                         `json:"id"`
	SourceConversation string                         `json:"source_conversation"`
	SourceLabel        string                         `json:"source_label"`
	TargetConversation string                         `json:"target_conversation"`
	TargetSession      string                         `json:"target_session"`
	Kind               string                         `json:"kind"`
	Title              string                         `json:"title"`
	Summary            string                         `json:"summary"`
	Action             string                         `json:"action"`
	Reason             string                         `json:"reason"`
	Detail             string                         `json:"detail,omitempty"`
	Options            []work.HumanInterventionOption `json:"options"`
	DocumentURL        string                         `json:"document_url,omitempty"`
	CreatedAt          int64                          `json:"created_at"`
	ReadAt             *int64                         `json:"read_at"`
	ResolvedAt         *int64                         `json:"resolved_at"`
	Withdrawn          bool                           `json:"withdrawn,omitempty"`
	Resolution         string                         `json:"resolution,omitempty"`
	SecretReceived     bool                           `json:"secret_received,omitempty"`
	Version            int64                          `json:"version"`
}

func humanInterventionOf(v work.HumanIntervention) humanInterventionWire {
	out := humanInterventionWire{ID: v.ID, SourceConversation: v.SourceConversation, SourceLabel: v.SourceLabel,
		TargetConversation: v.TargetConversation, TargetSession: v.TargetSession, Kind: v.Kind, Title: v.Title,
		Summary: v.Summary, Action: v.Action, Reason: v.Reason, Detail: v.Detail, Options: v.Options,
		DocumentURL: v.DocumentURL, CreatedAt: v.CreatedAt.Unix(), Resolution: v.Resolution, Withdrawn: v.Withdrawn, Version: v.Version}
	if out.Options == nil {
		out.Options = []work.HumanInterventionOption{}
	}
	if v.ReadAt != nil {
		at := v.ReadAt.Unix()
		out.ReadAt = &at
	}
	if v.ResolvedAt != nil {
		at := v.ResolvedAt.Unix()
		out.ResolvedAt = &at
	}
	return out
}

func (s *Service) humanInterventions() *app.HumanInterventions {
	return app.NewHumanInterventions(&s.runtime.Store.Work.Items, &s.runtime.Store.Work.Workflow)
}

// WritePersonSessionNote saves a note and its replayable response in one transaction.
// The caller has already admitted the person and resolved the live Session.
func WritePersonSessionNote(w http.ResponseWriter, r *http.Request, st *store.Store, actor string, raw []byte, note app.CreateHumanIntervention) {
	k, ok := daemonports.BeginWorkV2Write(st, w, r, actor, raw)
	if !ok {
		return
	}
	_, response, err := app.NewHumanInterventions(&st.Work.Items, &st.Work.Workflow).Create(r.Context(), note, k, func(v work.HumanIntervention) []byte {
		b, _ := json.Marshal(map[string]any{"ok": true, "note": humanInterventionOf(v)})
		return b
	})
	if err != nil {
		_ = st.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(response)
}

// HumanInterventions reads a target conversation and records only a
// person's explicit read or resolution. A draft sent to a composer is not an
// acknowledgement or authorization.
func (s *Service) HumanInterventions(w http.ResponseWriter, r *http.Request, parts []string) {
	actor := ""
	if r.Method == http.MethodGet {
		verdict := httptransport.AccessOf(r).Verdict()
		if httptransport.MachineAuthed(r) || !verdict.Allowed || !verdict.Caps.Has(auth.Read) {
			httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "A person with read access must open this Session.")
			return
		}
	} else {
		var ok bool
		actor, ok = daemonports.RequirePersonWorkV2(w, r)
		if !ok {
			return
		}
	}
	if len(parts) < 1 {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	target := httptransport.DecodeSegment(parts[0])
	if !strings.HasPrefix(target, conversationPrefix) || !workwire.IsWorkID(strings.TrimPrefix(target, conversationPrefix)) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "conversation_id_malformed", "Name the target as conversation:<lowercase UUID>.")
		return
	}
	conversation := strings.TrimPrefix(target, conversationPrefix)
	if len(parts) == 1 && r.Method == http.MethodGet {
		rows, pruned, err := s.humanInterventions().List(r.Context(), conversation)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		out := make([]humanInterventionWire, 0, len(rows))
		for _, row := range rows {
			wire := humanInterventionOf(row)
			if row.Kind == "secret" && row.ResolvedAt == nil && s.runtime.SecretPending != nil {
				wire.SecretReceived = s.runtime.SecretPending(row.ID, conversation)
			}
			out = append(out, wire)
		}
		httptransport.WriteJSON(w, map[string]any{"ok": true, "rows": out, "pruned_resolved": pruned})
		return
	}
	if len(parts) == 3 && workwire.IsWorkID(parts[1]) && parts[2] == "handoff" && r.Method == http.MethodPost {
		if s.runtime.SubmitSecret == nil {
			httptransport.WriteNoSuchRoute(w, r)
			return
		}
		s.runtime.SubmitSecret(w, r, conversation, parts[1], actor)
		return
	}
	if len(parts) == 3 && workwire.IsWorkID(parts[1]) && r.Method == http.MethodPost {
		action := parts[2]
		var body struct {
			ExpectedVersion int64  `json:"expected_version"`
			Resolution      string `json:"resolution"`
		}
		raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
		if !ok {
			return
		}
		k, ok := daemonports.BeginWorkV2Write(s.runtime.Store, w, r, actor, raw)
		if !ok {
			return
		}
		answer := func(v work.HumanIntervention) []byte {
			b, _ := json.Marshal(map[string]any{"ok": true, "note": humanInterventionOf(v)})
			return b
		}
		_, response, err := s.humanInterventions().Update(r.Context(), parts[1], conversation, action, body.Resolution, body.ExpectedVersion, k, answer)
		if err != nil {
			_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(response)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (s *Service) createHumanIntervention(w http.ResponseWriter, r *http.Request) {
	var body app.CreateHumanIntervention
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := daemonports.BeginWorkV2Write(s.runtime.Store, w, r, body.SourceConversation, raw)
	if !ok {
		return
	}
	release := func() { _ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k) }
	if s.runtime.Broker == nil {
		release()
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The live Session registry is unavailable.")
		return
	}
	source, err := s.runtime.Broker.Actions.LiveCaller(r.Context(), body.SourceConversation)
	if err != nil {
		release()
		WriteHumanInterventionIdentityError(w, err)
		return
	}
	target, err := s.runtime.FindSession(r.Context(), body.TargetSession)
	if err != nil || target.ConversationID == "" {
		release()
		httptransport.WriteRefusal(w, http.StatusConflict, "target_session_unavailable", "The target Session has no unique live conversation.")
		return
	}
	identity, err := s.runtime.Broker.Actions.WhoAmI(r.Context(), target.ConversationID)
	if err != nil || identity.TerminalID != target.ID {
		release()
		httptransport.WriteRefusal(w, http.StatusConflict, "target_session_ambiguous", "The target conversation does not resolve to that Session.")
		return
	}
	body.TargetConversation = target.ConversationID
	body.SourceLabel = source.Label
	if body.SourceLabel == "" {
		body.SourceLabel = source.ID
	}
	if body.DocumentURL != "" {
		if s.runtime.CloudMachineID != nil {
			body.TargetMachine = s.runtime.CloudMachineID()
		}
	}
	answer := func(v work.HumanIntervention) []byte {
		b, _ := json.Marshal(map[string]any{"ok": true, "note": humanInterventionOf(v)})
		return b
	}
	language := s.runtime.ProductLanguage()
	effect := func(v work.HumanIntervention) ledger.Effect {
		payload, _ := json.Marshal(outboxsvc.HumanInterventionPush{NoteID: v.ID, Terminal: v.TargetSession,
			Title: productcopy.Format(language, "note.title", nil),
			Body:  productcopy.Format(language, "note.body", map[string]string{"title": v.Title}),
			Tag:   "human-intervention-" + v.ID})
		return ledger.Effect{Kind: outboxsvc.EffectHumanInterventionPush, Subject: v.ID, Payload: payload}
	}
	_, response, effectID, err := s.humanInterventions().CreateWithEffect(r.Context(), body, k, answer, effect)
	if err != nil {
		release()
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	if effectID != 0 {
		go s.runtime.Broker.Actions.RunRecorded(context.WithoutCancel(r.Context()), []int64{effectID})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(response)
}

// WriteHumanInterventionIdentityError reports a Session identity refusal.
func WriteHumanInterventionIdentityError(w http.ResponseWriter, err error) {
	var refusal model.Refusal
	if errors.As(err, &refusal) {
		if refusal.RawMessage {
			httptransport.WriteRawRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		} else {
			httptransport.WriteRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		}
		return
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The source Session could not be verified.")
}

// Agents can inspect and withdraw only notes attributed to their live Session.
func (s *Service) manageHumanInterventions(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		SourceConversation string `json:"source_conversation"`
		ExpectedVersion    int64  `json:"expected_version"`
		Reason             string `json:"reason"`
	}
	var raw []byte
	if r.Method == http.MethodGet {
		body.SourceConversation = r.URL.Query().Get("source_conversation")
	} else {
		var ok bool
		raw, ok = daemonports.ReadWorkV2Body(w, r, &body)
		if !ok {
			return
		}
	}
	if s.runtime.Broker == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The live Session registry is unavailable.")
		return
	}
	if _, err := s.runtime.Broker.Actions.LiveCaller(r.Context(), body.SourceConversation); err != nil {
		WriteHumanInterventionIdentityError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		rows, err := s.runtime.Store.Work.Workflow.SourceHumanInterventions(r.Context(), body.SourceConversation)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		out := []humanInterventionWire{}
		for _, row := range rows {
			out = append(out, humanInterventionOf(row))
		}
		httptransport.WriteJSON(w, map[string]any{"ok": true, "rows": out})
		return
	}
	k, ok := daemonports.BeginWorkV2Write(s.runtime.Store, w, r, body.SourceConversation, raw)
	if !ok {
		return
	}
	answer := func(v work.HumanIntervention) []byte {
		b, _ := json.Marshal(map[string]any{"ok": true, "note": humanInterventionOf(v)})
		return b
	}
	_, response, err := s.humanInterventions().Withdraw(r.Context(), id, body.SourceConversation, body.Reason, body.ExpectedVersion, k, answer)
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(response)
}

// AgentHumanInterventions dispatches an authenticated Session’s note operations.
func (s *Service) AgentHumanInterventions(w http.ResponseWriter, r *http.Request, parts []string) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusUnauthorized, "machine_required", "Only an authenticated Session may use this route.")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.manageHumanInterventions(w, r, "")
	case len(parts) == 1 && r.Method == http.MethodPost:
		s.createHumanIntervention(w, r)
	case len(parts) == 3 && workwire.IsWorkID(parts[1]) && parts[2] == "withdraw" && r.Method == http.MethodPost:
		s.manageHumanInterventions(w, r, parts[1])
	case len(parts) == 3 && workwire.IsWorkID(parts[1]) && parts[2] == "claim" && r.Method == http.MethodPost && s.runtime.ClaimSecret != nil:
		s.runtime.ClaimSecret(w, r, parts[1])
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}
