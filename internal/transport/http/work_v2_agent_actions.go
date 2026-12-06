package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func (s *Server) agentProposeItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID           string `json:"project_id"`
		Kind                string `json:"kind"`
		Title               string `json:"title"`
		Description         string `json:"description"`
		Reason              string `json:"reason"`
		SuggestedAcceptance string `json:"suggested_acceptance"`
		SessionID           string `json:"session_id"`
		SourceWorkID        string `json:"source_work_id"`
		SourceTodoID        string `json:"source_todo_id"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	project, ok := s.workV2Project(r.Context(), body.ProjectID)
	if !ok {
		// An empty project_id means the proposing Session's own Project,
		// as the refusal below promises (review of 66b86a989).
		cwd := ""
		if strings.TrimSpace(body.ProjectID) == "" && s.broker != nil {
			if sess, err := s.broker.LiveRootSession(r.Context(), body.SessionID); err == nil {
				cwd = sess.CWD
			}
		}
		project, ok = s.workV2Projects(r.Context()).resolve(body.ProjectID, cwd)
	}
	if !ok {
		writeRefusal(w, http.StatusUnprocessableEntity, "project_not_found", workV2ProjectNotFound)
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	p, err := s.workV2().Propose(r.Context(), work.ProposalV2{
		ProjectID:           project.ID,
		ProjectPath:         project.Path,
		Kind:                work.Kind(body.Kind),
		Title:               body.Title,
		Description:         body.Description,
		Reason:              body.Reason,
		SuggestedAcceptance: body.SuggestedAcceptance,
		SessionID:           body.SessionID,
		SourceWorkID:        body.SourceWorkID,
		SourceTodoID:        body.SourceTodoID,
	})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	answer, _ := json.Marshal(map[string]any{"ok": true, "proposal": proposalV2Of(p)})
	if err := s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}); err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *Server) agentReopenItem(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Reason          string `json:"reason"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().ReopenIncomplete(r.Context(), id, app.AgentReopenWorkV2{
		ExpectedVersion: body.ExpectedVersion, SessionID: body.SessionID, Reason: body.Reason,
	}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(itemOf(v))
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) agentAdvancePhase(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		ExpectedVersion    int64                   `json:"expected_version"`
		SessionID          string                  `json:"session_id"`
		Next               string                  `json:"next"`
		Verification       string                  `json:"verification"`
		Candidate          *workV2CandidateRequest `json:"candidate"`
		Landing            *workV2LandingRequest   `json:"landing"`
		NoLandingReason    string                  `json:"no_landing_reason"`
		Deployment         string                  `json:"deployment"`
		NoDeploymentReason string                  `json:"no_deployment_reason"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	catalog := s.workV2Projects(r.Context())
	item, err := s.workV2().Item(r.Context(), id)
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	var candidate *contract.WorkGateCandidateReceipt
	roundID, attemptID := "", ""
	if item.Item.Phase == work.PhaseImplementing && work.Phase(body.Next) == work.PhaseVerifying && item.Item.VerifyGate {
		candidate, err = verifyWorkV2Candidate(r.Context(), gitadapter.New(), item, body.SessionID,
			body.Candidate, time.Now().Truncate(time.Second))
		if err != nil {
			_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			s.writeWorkV2Error(w, err)
			return
		}
		roundID = newWorkV2UUID()
		attemptID = deterministicWorkGateID(roundID + ":attempt:0")
	}
	if refusal := noLandingWithLanding(body.NoLandingReason, body.Landing); refusal != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, refusal)
		return
	}
	var detections []orchestrator.LandingDetection
	if work.Phase(body.Next) == work.PhaseDeploying {
		if _, detections, err = s.detectItemLandings(r.Context(), id); err != nil {
			_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			s.writeWorkV2Error(w, err)
			return
		}
	}
	repo := item.Item.ProjectPath
	if body.Landing != nil && strings.TrimSpace(body.Landing.Project) != "" {
		other, ok := catalog[strings.TrimSpace(body.Landing.Project)]
		if !ok {
			_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			writeRefusal(w, http.StatusUnprocessableEntity, "landing_project_not_found",
				"landing.project names no Project in the current catalog.")
			return
		}
		repo = other.Path
	}
	landing, landingErr := verifyWorkV2DirectLanding(r.Context(), gitadapter.New(), item, body.SessionID, repo, body.Landing)
	if landingErr != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, landingErr)
		return
	}
	var effects []store.Effect
	if work.Phase(body.Next) == work.PhaseDone {
		effects = []store.Effect{workV2CompletionEffect(item, body.SessionID, s.productLanguage())}
	}
	var answer []byte
	changed, err := s.workV2().Advance(r.Context(), id, app.AdvanceWorkV2{
		ExpectedVersion:    app.AgentExpectedVersion(body.ExpectedVersion),
		SessionID:          body.SessionID,
		Next:               work.Phase(body.Next),
		Verification:       body.Verification,
		Landing:            landing,
		NoLandingReason:    body.NoLandingReason,
		Deployment:         body.Deployment,
		NoDeploymentReason: body.NoDeploymentReason,
		Actor:              body.SessionID,
		Effects:            effects,
		Candidate:          candidate,
		RoundID:            roundID,
		AttemptID:          attemptID,
	}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(s.workV2ItemOf(catalog, v))
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, withDetections(err, detections))
		return
	}
	s.broker.RunEffects(r.Context(), changed.EffectIDs)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) agentAddDocumentOrStep(w http.ResponseWriter, r *http.Request, id, kind string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Role            string `json:"role"`
		Title           string `json:"title"`
		Body            string `json:"body"`
		Reference       string `json:"reference"`
		Position        int64  `json:"position"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	file := func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(itemOf(v))
		return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
	}
	var err error
	if kind == "documents" {
		_, err = s.workV2().AddDocument(r.Context(), id, app.AddDocumentV2{
			ExpectedVersion: app.AgentExpectedVersion(body.ExpectedVersion),
			SessionID:       body.SessionID,
			Role:            body.Role,
			Title:           body.Title,
			Body:            body.Body,
			Reference:       body.Reference,
			Position:        body.Position,
		}, file)
	} else {
		_, err = s.workV2().AddStep(r.Context(), id, app.AddStepV2{
			ExpectedVersion: app.AgentExpectedVersion(body.ExpectedVersion),
			SessionID:       body.SessionID,
			Title:           body.Title,
			Position:        body.Position,
		}, file)
	}
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *Server) agentDeleteDocument(w http.ResponseWriter, r *http.Request, id, docID string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().DeleteDocument(r.Context(), id, docID, body.SessionID, app.AgentExpectedVersion(body.ExpectedVersion),
		func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = workV2Answer(itemOf(v))
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) agentChangeStep(w http.ResponseWriter, r *http.Request, id, stepID, action string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Reason          string `json:"reason"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().ChangeStep(r.Context(), id, stepID, body.SessionID, app.AgentExpectedVersion(body.ExpectedVersion), action, body.Reason,
		func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = workV2Answer(itemOf(v))
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) agentSessionTodosRoute(w http.ResponseWriter, r *http.Request, parts []string) {
	sessionID := parts[1]
	if err := s.bindFirstSessionTodos(r.Context(), sessionID); err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		s.agentListSessionTodos(w, r, sessionID)
	case len(parts) == 2 && r.Method == http.MethodPost:
		s.agentAddSessionTodos(w, r, sessionID)
	case len(parts) == 4 && parts[3] == "take" && r.Method == http.MethodPost:
		s.agentTakeSessionTodo(w, r, sessionID, parts[2])
	case len(parts) == 4 && parts[3] == "complete" && r.Method == http.MethodPost:
		s.agentCompleteSessionTodo(w, r, sessionID, parts[2])
	default:
		writeNoSuchRoute(w, r)
	}
}

func (s *Server) agentListSessionTodos(w http.ResponseWriter, r *http.Request, sessionID string) {
	rows, truncated, err := s.workV2().DirectTodos(r.Context(), sessionID, false, true)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	out := make([]directTodoV2Wire, 0, len(rows))
	for _, td := range rows {
		images, imageErr := s.workV2().DirectTodoImages(r.Context(), td.ID)
		if imageErr != nil {
			s.writeWorkV2Error(w, imageErr)
			return
		}
		out = append(out, directTodoWire(td, images))
	}
	items, itemTruncated, err := s.workV2().List(r.Context(), "", sessionID, "open", "")
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	recent, recentTruncated, err := s.workV2().RecentlyCompleted(r.Context(), sessionID)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	itemOf := func(v app.WorkV2View) workV2ItemWire { return s.workV2ItemOf(nil, v) }
	if len(items)+len(recent) > 0 {
		itemOf = s.workV2ItemProjector(r.Context())
	}
	assigned := make([]workV2ItemWire, 0, len(items))
	for _, item := range items {
		assigned = append(assigned, itemOf(item))
	}
	completed := make([]workV2ItemWire, 0, len(recent))
	for _, item := range recent {
		completed = append(completed, itemOf(item))
	}
	answer := map[string]any{
		"ok":             true,
		"assigned_items": assigned,
		"recent_items":   completed,
		"direct_todos":   out,
		"truncated":      truncated || itemTruncated || recentTruncated,
	}
	s.addUnacknowledgedCompletions(r.Context(), answer, sessionID)
	s.addTodoAutoTake(answer)
	writeJSON(w, answer)
}

func (s *Server) agentCompleteSessionTodo(w http.ResponseWriter, r *http.Request, sessionID, todoID string) {
	var body struct{}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, sessionID, raw)
	if !ok {
		return
	}
	var answer []byte
	_, err := s.workV2().CompleteDirectTodo(r.Context(), todoID, sessionID, sessionID, false,
		func(td work.DirectTodoV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = directTodoAnswer(td, nil)
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}
