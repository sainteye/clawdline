package workv2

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
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

func (s *workCore) agentProposeItem(w http.ResponseWriter, r *http.Request) {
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
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	project, ok := s.runtime.FindProject(r.Context(), body.ProjectID)
	if !ok {
		// An empty project_id means the proposing Session's own Project,
		// as the refusal below promises (review of 66b86a989).
		cwd := ""
		if strings.TrimSpace(body.ProjectID) == "" && s.runtime.Broker != nil {
			if sess, err := s.runtime.Broker.LiveRootSession(r.Context(), body.SessionID); err == nil {
				cwd = sess.CWD
			}
		}
		project, ok = s.Projects(r.Context()).resolve(body.ProjectID, cwd)
	}
	if !ok {
		httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, "project_not_found", workV2ProjectNotFound)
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	answer, _ := json.Marshal(map[string]any{"ok": true, "proposal": proposalV2Of(p)})
	if err := s.runtime.Store.Tasks.Receipts.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}); err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *workCore) agentReopenItem(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Reason          string `json:"reason"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().ReopenIncomplete(r.Context(), id, app.AgentReopenWorkV2{
		ExpectedVersion: body.ExpectedVersion, SessionID: body.SessionID, Reason: body.Reason,
	}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(itemOf(v))
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) agentAdvancePhase(w http.ResponseWriter, r *http.Request, id string) {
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
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	catalog := s.Projects(r.Context())
	item, err := s.workV2().Item(r.Context(), id)
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	var candidate *contract.WorkGateCandidateReceipt
	roundID, attemptID := "", ""
	if item.Item.Phase == work.PhaseImplementing && work.Phase(body.Next) == work.PhaseVerifying && item.Item.VerifyGate {
		candidate, err = verifyWorkV2Candidate(r.Context(), gitadapter.New(), item, body.SessionID,
			body.Candidate, time.Now().Truncate(time.Second))
		if err != nil {
			_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		roundID = newWorkV2UUID()
		attemptID = deterministicWorkGateID(roundID + ":attempt:0")
	}
	if refusal := noLandingWithLanding(body.NoLandingReason, body.Landing); refusal != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, refusal)
		return
	}
	var detections []orchestrator.LandingDetection
	if work.Phase(body.Next) == work.PhaseDeploying {
		if _, detections, err = s.detectItemLandings(r.Context(), id); err != nil {
			_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			daemonports.WriteWorkV2Error(w, err)
			return
		}
	}
	repo := item.Item.ProjectPath
	if body.Landing != nil && strings.TrimSpace(body.Landing.Project) != "" {
		other, ok := catalog[strings.TrimSpace(body.Landing.Project)]
		if !ok {
			_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, "landing_project_not_found",
				"landing.project names no Project in the current catalog.")
			return
		}
		repo = other.Path
	}
	landing, landingErr := verifyWorkV2DirectLanding(r.Context(), gitadapter.New(), item, body.SessionID, repo, body.Landing)
	if landingErr != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, landingErr)
		return
	}
	var effects []store.Effect
	if work.Phase(body.Next) == work.PhaseDone {
		effects = []store.Effect{workV2CompletionEffect(item, body.SessionID, s.runtime.ProductLanguage())}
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
		answer = workV2Answer(s.ItemWire(catalog, v))
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, withDetections(err, detections))
		return
	}
	s.runtime.Broker.RunEffects(r.Context(), changed.EffectIDs)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) agentAddDocumentOrStep(w http.ResponseWriter, r *http.Request, id, kind string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Role            string `json:"role"`
		Title           string `json:"title"`
		Body            string `json:"body"`
		Reference       string `json:"reference"`
		Position        int64  `json:"position"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *workCore) agentDeleteDocument(w http.ResponseWriter, r *http.Request, id, docID string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().DeleteDocument(r.Context(), id, docID, body.SessionID, app.AgentExpectedVersion(body.ExpectedVersion),
		func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = workV2Answer(itemOf(v))
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) agentChangeStep(w http.ResponseWriter, r *http.Request, id, stepID, action string) {
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SessionID       string `json:"session_id"`
		Reason          string `json:"reason"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
	var answer []byte
	_, err := s.workV2().ChangeStep(r.Context(), id, stepID, body.SessionID, app.AgentExpectedVersion(body.ExpectedVersion), action, body.Reason,
		func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = workV2Answer(itemOf(v))
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) agentSessionTodosRoute(w http.ResponseWriter, r *http.Request, parts []string) {
	sessionID := parts[1]
	if err := s.bindFirstSessionTodos(r.Context(), sessionID); err != nil {
		daemonports.WriteWorkV2Error(w, err)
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
		httptransport.WriteNoSuchRoute(w, r)
	}
}

func (s *workCore) agentListSessionTodos(w http.ResponseWriter, r *http.Request, sessionID string) {
	rows, truncated, err := s.workV2().DirectTodos(r.Context(), sessionID, false, true)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	out := make([]workv2.DirectTodoWire, 0, len(rows))
	for _, td := range rows {
		images, imageErr := s.workV2().DirectTodoImages(r.Context(), td.ID)
		if imageErr != nil {
			daemonports.WriteWorkV2Error(w, imageErr)
			return
		}
		out = append(out, directTodoWire(td, images))
	}
	items, itemTruncated, err := s.workV2().List(r.Context(), "", sessionID, "open", "")
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	recent, recentTruncated, err := s.workV2().RecentlyCompleted(r.Context(), sessionID)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	itemOf := func(v app.WorkV2View) workV2ItemWire { return s.ItemWire(nil, v) }
	if len(items)+len(recent) > 0 {
		itemOf = s.ItemProjector(r.Context())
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
	httptransport.WriteJSON(w, answer)
}

func (s *workCore) agentCompleteSessionTodo(w http.ResponseWriter, r *http.Request, sessionID, todoID string) {
	var body struct{}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}
