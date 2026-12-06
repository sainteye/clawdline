package http

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func (s *Server) workV2Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := requirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		ProjectID          string            `json:"project_id"`
		Kind               string            `json:"kind"`
		Title              string            `json:"title"`
		Description        string            `json:"description"`
		AcceptanceCriteria string            `json:"acceptance_criteria"`
		DeploymentPolicy   string            `json:"deployment_policy"`
		ReviewRequired     bool              `json:"review_required"`
		IssueSync          *issueSyncRequest `json:"issue_sync"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	catalog := s.workV2Projects(r.Context())
	p, ok := catalog[body.ProjectID]
	if !ok {
		writeRefusal(w, http.StatusUnprocessableEntity, "project_not_found", "Choose a Project from the current Project catalog.")
		return
	}
	target, ok := s.issueSyncTarget(w, r, p.Path, body.IssueSync)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	var answer []byte
	v, err := s.workV2().Create(r.Context(), app.NewWorkV2{
		ProjectID: p.ID, ProjectPath: p.Path, Kind: work.Kind(body.Kind),
		Title: body.Title, Description: body.Description, AcceptanceCriteria: body.AcceptanceCriteria,
		DeploymentPolicy: work.DeploymentPolicy(body.DeploymentPolicy), ReviewRequired: body.ReviewRequired,
		Actor: actor, IssueTarget: target,
	}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(s.workV2ItemOf(catalog, v))
		return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
	})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	if target != nil {
		s.wakeIssueSync()
	}
	_ = v
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *Server) workV2Edit(w http.ResponseWriter, r *http.Request, id string, person bool) {
	actor := ""
	if person {
		var ok bool
		actor, ok = requirePersonWorkV2(w, r)
		if !ok {
			return
		}
	} else if !machineAuthed(r) {
		writeRefusal(w, http.StatusUnauthorized, "machine_required", "Only an authenticated Session may use this route.")
		return
	}
	var body struct {
		ExpectedVersion    int64           `json:"expected_version"`
		Title              *string         `json:"title"`
		Description        *string         `json:"description"`
		AcceptanceCriteria *string         `json:"acceptance_criteria"`
		Condition          *string         `json:"condition"`
		UserAction         *string         `json:"user_action"`
		DecisionID         *string         `json:"decision_id"`
		ReviewRequired     *bool           `json:"review_required"`
		SessionID          string          `json:"session_id"`
		Phase              json.RawMessage `json:"phase"`
		Base               *struct {
			Title              *string `json:"title"`
			Description        *string `json:"description"`
			AcceptanceCriteria *string `json:"acceptance_criteria"`
			ReviewRequired     *bool   `json:"review_required"`
		} `json:"base"`
		OverwriteConflicts bool `json:"overwrite_conflicts"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	if body.Phase != nil {
		message := "An item's phase is not edited; it moves through the item's own actions."
		if !person {
			message = "An item's phase is not edited; the owning Session moves it with POST /v1/work/v2/agent/items/" +
				id + "/phase (clawdline item phase)."
			writeRawRefusal(w, http.StatusBadRequest, "phase_not_editable", message)
			return
		}
		writeRefusal(w, http.StatusBadRequest, "phase_not_editable", message)
		return
	}
	if !person {
		actor = body.SessionID
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var condition *work.Condition
	if body.Condition != nil {
		v := work.Condition(*body.Condition)
		condition = &v
	}
	expected := body.ExpectedVersion
	if !person {
		expected = app.AgentExpectedVersion(expected)
	}
	var base *app.EditWorkV2Base
	if body.Base != nil {
		base = &app.EditWorkV2Base{
			Title: body.Base.Title, Description: body.Base.Description,
			AcceptanceCriteria: body.Base.AcceptanceCriteria, ReviewRequired: body.Base.ReviewRequired,
		}
	}
	var answer []byte
	_, err := s.workV2().Edit(r.Context(), id, app.EditWorkV2{
		ExpectedVersion: expected, Base: base, OverwriteConflicts: body.OverwriteConflicts,
		Title: body.Title, Description: body.Description, AcceptanceCriteria: body.AcceptanceCriteria,
		Condition: condition, UserAction: body.UserAction, DecisionID: body.DecisionID,
		ReviewRequired: body.ReviewRequired, Actor: actor, OwnerSession: body.SessionID, Person: person,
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

func (s *Server) agentReviseAcceptance(w http.ResponseWriter, r *http.Request, id string) {
	if !machineAuthed(r) {
		writeRefusal(w, http.StatusUnauthorized, "machine_required", "Only an authenticated Session may use this route.")
		return
	}
	var body struct {
		ExpectedVersion    int64  `json:"expected_version"`
		SessionID          string `json:"session_id"`
		AcceptanceCriteria string `json:"acceptance_criteria"`
		Via                struct {
			Run string `json:"run"`
		} `json:"via"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, body.SessionID, raw)
	if !ok {
		return
	}
	refuse := s.relayRefuser(w, r, k)
	run, sess, err := s.relaySession(r.Context(), body.Via.Run, body.SessionID,
		"A revision needs the run of the person's explicit message to this Session.", "nothing was revised")
	if err != nil {
		refuse(err)
		return
	}
	criteria := body.AcceptanceCriteria
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	_, err = s.workV2().Edit(r.Context(), id, app.EditWorkV2{
		ExpectedVersion: body.ExpectedVersion, AcceptanceCriteria: &criteria,
		OwnerSession: sess.ConversationID, Actor: sess.ConversationID, RevisionRun: run,
	}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer, _ = json.Marshal(map[string]any{
			"ok": true, "item": itemOf(v),
			"acceptance_source": map[string]any{
				"run": run.ID, "session_id": run.Session, "at": run.At.Unix(), "excerpt": run.Excerpt,
			},
		})
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	if err != nil {
		refuse(err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func newWorkV2UUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (s *Server) workV2PersonAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "This action is made with POST.")
		return
	}
	actor, ok := requirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		ExpectedVersion int64             `json:"expected_version"`
		Mode            string            `json:"mode"`
		TerminalID      string            `json:"terminal_id"`
		Assistant       string            `json:"assistant"`
		Model           string            `json:"model"`
		Persona         string            `json:"persona"`
		Kind            work.Kind         `json:"kind"`
		Reason          string            `json:"reason"`
		Note            string            `json:"note"`
		IssueSync       *issueSyncRequest `json:"issue_sync"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	var target *work.IssueTarget
	if body.IssueSync != nil {
		if action != "assign" {
			writeRefusal(w, http.StatusBadRequest, "bad_request", "Issue sync is chosen when an item is created or assigned.")
			return
		}
		item, err := s.workV2().Item(r.Context(), id)
		if err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
		if target, ok = s.issueSyncTarget(w, r, item.Item.ProjectPath, body.IssueSync); !ok {
			return
		}
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	file := func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(itemOf(v))
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	}
	var out app.WorkV2View
	var err error
	var convertingOwner work.AssignmentV2
	if action == "convert" {
		before, readErr := s.workV2().Item(r.Context(), id)
		if readErr != nil {
			_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			s.writeWorkV2Error(w, readErr)
			return
		}
		convertingOwner = workV2ActiveOwner(before)
	}
	switch action {
	case "assign":
		if target != nil {
			err = s.workV2().LinkIssue(r.Context(), id, *target, actor)
		}
		if err == nil {
			out, err = s.assignWorkV2By(r.Context(), id, actor, "", body.ExpectedVersion, body.Mode, body.TerminalID,
				body.Assistant, body.Model, body.Persona, file)
		}
		if err == nil && target != nil {
			s.wakeIssueSync()
		}
	case "remind":
		out, err = s.remindWorkV2(r.Context(), id, body.ExpectedVersion)
		if err == nil {
			answer = workV2Answer(itemOf(out))
			err = s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
		}
	case "unassign":
		out, err = s.workV2().Unassign(r.Context(), id, body.ExpectedVersion, actor, file)
	case "convert":
		out, err = s.workV2().ConvertKind(r.Context(), id, app.ConvertKindV2{
			ExpectedVersion: body.ExpectedVersion, Kind: body.Kind, Actor: actor,
		}, file)
	case "cancel":
		out, err = s.workV2().Cancel(r.Context(), id, body.ExpectedVersion, actor, body.Reason, file)
	case "complete":
		out, err = s.workV2().Complete(r.Context(), id, body.ExpectedVersion, actor, body.Note, file)
	case "reopen":
		out, err = s.workV2().Reopen(r.Context(), id, body.ExpectedVersion, actor, file)
	default:
		err = &app.WorkError{Status: http.StatusNotFound, Code: "action_not_found", Message: "No such person-owned item action."}
	}
	_ = out
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	if action == "convert" && convertingOwner.ID != "" {
		s.tellFormerOwner(r.Context(), convertingOwner, productcopy.BoardInstruction(s.workV2AgentLanguage(), "converted", map[string]string{"id": id}))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) remindWorkV2(ctx context.Context, id string, expected int64) (app.WorkV2View, error) {
	item, err := s.workV2().Item(ctx, id)
	if err != nil {
		return app.WorkV2View{}, err
	}
	if item.Item.Version != expected {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "version_conflict", Message: "The item changed; reread it before writing."}
	}
	if item.Item.Phase.Terminal() {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "item_terminal", Message: "A completed or cancelled item has no active Session to remind."}
	}
	var active *work.AssignmentV2
	for n := range item.Assignments {
		assignment := &item.Assignments[n]
		if assignment.State == "active" && assignment.SessionID == item.Item.OwnerSession {
			active = assignment
			break
		}
	}
	if item.Item.OwnerSession == "" || active == nil || active.TerminalID == "" {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "item_unassigned", Message: "Assign this item to a Session before sending a reminder."}
	}
	sess, findErr := s.actions().Find(ctx, active.TerminalID)
	if findErr != nil {
		return app.WorkV2View{}, workV2ReminderError(findErr)
	}
	if sess.ConversationID != active.SessionID {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "assignment_session_changed", Message: "The assigned terminal now belongs to another Session; reassign the item before reminding it."}
	}
	brief := workV2ReminderBrief(item.Item, s.workV2AgentLanguage())
	if _, sendErr := s.actions().Send(ctx, active.TerminalID, brief); sendErr != nil {
		return app.WorkV2View{}, workV2ReminderError(sendErr)
	}
	return item, nil
}

func workV2ReminderError(err error) error {
	var refusal app.Refusal
	if !errors.As(err, &refusal) {
		return &app.WorkError{Status: http.StatusBadGateway, Code: "reminder_failed", Message: err.Error()}
	}
	status := http.StatusBadGateway
	switch refusal.Code {
	case "session_not_found":
		status = http.StatusConflict
	case "session_unknown":
		status = http.StatusServiceUnavailable
	case "busy":
		status = http.StatusTooManyRequests
	case "backend_unsupported":
		status = http.StatusNotImplemented
	}
	return &app.WorkError{Status: status, Code: refusal.Code, Message: refusal.Detail}
}

func (s *Server) assignWorkV2(ctx context.Context, id, actor string, expected int64, mode, terminalID, assistant, model string,
	file app.WorkV2Filer) (app.WorkV2View, error) {
	return s.assignWorkV2By(ctx, id, actor, "", expected, mode, terminalID, assistant, model, "", file)
}

func checkWorkV2Persona(mode, id string) error {
	if id == "" {
		return nil
	}
	if mode == "existing_session" {
		return &app.WorkError{Status: http.StatusUnprocessableEntity, Code: "persona_not_applicable",
			Message: "A persona is chosen when a new Session opens; an existing Session keeps the one it was opened with. Nothing was assigned."}
	}
	_, builtin := persona.Known(id)
	if mode == "new_session" && !builtin && !squad.ValidCustomID(id) {
		return &app.WorkError{Status: http.StatusBadRequest, Code: "unknown_persona",
			Message: "persona must be one of: " + strings.Join(persona.IDs(), ", ") + ". Nothing was assigned."}
	}
	return nil
}

func (s *Server) workV2ParentOf(ctx context.Context, item work.ItemV2) (work.ItemV2, bool) {
	if item.ParentID == "" {
		return work.ItemV2{}, false
	}
	parent, err := s.workV2().Item(ctx, item.ParentID)
	return parent.Item, err == nil
}

func (s *Server) assignWorkV2By(ctx context.Context, id, actor, epicOwner string, expected int64,
	mode, terminalID, assistant, model, personaID string, file app.WorkV2Filer) (app.WorkV2View, error) {
	return s.assignWorkV2Via(ctx, id, actor, epicOwner, expected, mode, terminalID, assistant, model, personaID, nil, file)
}

func (s *Server) assignWorkV2Via(ctx context.Context, id, actor, epicOwner string, expected int64,
	mode, terminalID, assistant, model, personaID string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	if err := checkWorkV2Persona(mode, personaID); err != nil {
		return app.WorkV2View{}, err
	}
	language := s.workV2AgentLanguage()
	if mode == "existing_session" {
		return s.assignWorkV2ExistingSession(ctx, id, actor, epicOwner, expected, terminalID, language, claim, file)
	}
	if mode != "new_session" || s.broker == nil {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusUnprocessableEntity, Code: "invalid_assignment", Message: "Choose an existing Session or a new Session."}
	}
	return s.assignWorkV2NewSession(ctx, id, actor, epicOwner, expected, assistant, model, personaID, language, claim, file)
}

func resolveWorkV2CycleBase(ctx context.Context, projectPath string, briefItem work.ItemV2) (string, error) {
	if !briefItem.VerifyGate || briefItem.CycleBaseCommit != "" {
		return briefItem.CycleBaseCommit, nil
	}
	cycleBase, err := gitadapter.New().ResolveCommit(ctx, projectPath, "HEAD")
	if err != nil {
		return "", &app.WorkError{Status: http.StatusConflict, Code: "verification_repository_unreadable",
			Message: "The item's Project repository HEAD could not be captured before assignment."}
	}
	return cycleBase, nil
}

func (s *Server) assignWorkV2ExistingSession(ctx context.Context, id, actor, epicOwner string, expected int64,
	terminalID, language string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	sess, err := s.actions().Find(ctx, terminalID)
	if err != nil {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable", Message: err.Error()}
	}
	item, err := s.workV2().Item(ctx, id)
	if err != nil {
		return app.WorkV2View{}, err
	}
	if !sessionInProject(sess, item.Item) {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "project_mismatch", Message: "The chosen Session is not working in this item's Project."}
	}
	briefItem, err := s.workV2().PreviewAssignment(ctx, item.Item)
	if err != nil {
		return app.WorkV2View{}, err
	}
	cycleBase, err := resolveWorkV2CycleBase(ctx, item.Item.ProjectPath, briefItem)
	if err != nil {
		return app.WorkV2View{}, err
	}
	previous := workV2ActiveOwner(item)
	if previous.SessionID == sess.ConversationID {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "assignment_unchanged",
			Message: "That Session already owns this item; choose another Session, or remind it instead."}
	}
	assigned, err := s.workV2().Assign(ctx, id, app.AssignWorkV2{
		ExpectedVersion: expected, Mode: "existing_session",
		SessionID: sess.ConversationID, TerminalID: sess.ID, Assistant: string(sess.Assistant),
		Actor: actor, EpicOwner: epicOwner, Claim: claim, CycleBaseCommit: cycleBase,
	}, false, nil)
	if err != nil {
		return app.WorkV2View{}, err
	}
	brief := workV2AssignmentBriefForItem(assigned.Item, language)
	if previous.ID != "" {
		brief = workV2ReassignmentBriefForItem(assigned.Item, language)
		s.tellReleasedOwner(ctx, previous, id, item.Item.Title)
	}
	if parent, ok := s.workV2ParentOf(ctx, item.Item); ok {
		brief += " " + workV2ParentNote(parent, language)
	}
	if _, sendErr := s.actions().SendIfIdle(ctx, sess.ID, brief); sendErr != nil {
		refusal, deferred := sendErr.(app.Refusal)
		if !deferred || refusal.Code != "session_not_idle" {
			condition := work.ConditionAssignedUnnotified
			if changed, editErr := s.workV2().Edit(ctx, id, app.EditWorkV2{
				ExpectedVersion: assigned.Item.Version, Condition: &condition, Actor: actor, Person: true,
			}, nil); editErr == nil {
				assigned = changed
			}
		}
	}
	if file != nil {
		if k, a, ok := file(assigned); ok {
			if err := s.store.CompleteReceipt(ctx, k, a); err != nil {
				return assigned, err
			}
		}
	}
	return assigned, nil
}

func (s *Server) formatWorkV2RootScope(ctx context.Context, id string, item work.ItemV2, previous work.AssignmentV2, language string) (string, string) {
	scope := item.Description
	if previous.ID != "" {
		scope = workV2TakeoverNote(item.Phase, language) + "\n\n" + scope
	}
	references := "Board item: " + item.ID
	if parent, ok := s.workV2ParentOf(ctx, item); ok {
		scope = workV2ParentNote(parent, language) + "\n\n" + scope
		references += "; parent Epic: " + parent.ID
	}
	if len(scope) > orchestrator.AssignmentFieldLimit() {
		continuation := "\n\nThe description continues on Board item " + id + "; read it in full before planning."
		cut := orchestrator.AssignmentFieldLimit() - len(continuation)
		for !utf8.RuneStart(scope[cut]) {
			cut--
		}
		scope = scope[:cut] + continuation
	}
	return scope, references
}

func (s *Server) assignWorkV2NewSession(ctx context.Context, id, actor, epicOwner string, expected int64,
	assistant, model, personaID, language string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	switch assistant {
	case "":
		assistant = "codex"
	case "codex", "claude", "antigravity", "grok":
	default:
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusUnprocessableEntity, Code: "invalid_assistant",
			Message: "A new Session is opened with codex, claude, antigravity or grok."}
	}
	if model == "" {
		model = "default"
	}
	item, err := s.workV2().Item(ctx, id)
	if err != nil {
		return app.WorkV2View{}, err
	}
	if personaID != "" {
		snapshot, err := s.ResolveSquadLaunch(ctx, personaID, item.Item.ProjectPath)
		if err != nil {
			if errors.Is(err, ErrSquadLaunchDefinition) {
				return app.WorkV2View{}, &app.WorkError{Status: http.StatusBadRequest, Code: "unknown_persona", Message: "No installed role has that ID."}
			}
			return app.WorkV2View{}, err
		}
		if (epicOwner != "" || claim != nil) && !snapshot.AutoAssignEnabled {
			return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "persona_disabled_for_auto_assignment", Message: "This role is disabled for automatic assignment in the target Project."}
		}
	}
	previous := workV2ActiveOwner(item)
	briefItem, err := s.workV2().PreviewAssignment(ctx, item.Item)
	if err != nil {
		return app.WorkV2View{}, err
	}
	cycleBase, err := resolveWorkV2CycleBase(ctx, item.Item.ProjectPath, briefItem)
	if err != nil {
		return app.WorkV2View{}, err
	}
	scope, references := s.formatWorkV2RootScope(ctx, id, item.Item, previous, language)
	assignmentID, requestID := newWorkV2UUID(), newWorkV2UUID()
	pending, err := s.workV2().Assign(ctx, id, app.AssignWorkV2{
		ExpectedVersion: expected, Mode: "new_session",
		Assistant: assistant, Model: model, Actor: actor, AssignmentID: assignmentID,
		EpicOwner: epicOwner, Claim: claim, Persona: personaID,
		GatePreview:     &app.WorkV2GateSettings{Planning: briefItem.PlanningGate, Verify: briefItem.VerifyGate},
		CycleBaseCommit: cycleBase,
	}, true, nil)
	if err != nil {
		return app.WorkV2View{}, err
	}
	ra, _, openErr := s.broker.OpenRootAssignment(ctx, requestID, orchestrator.RootAssignmentRequest{
		RequestID: requestID, Assistant: assistant, Model: model, Persona: personaID, ProjectDir: item.Item.ProjectPath,
		Label: item.Item.Title, Assignment: orchestrator.Assignment{
			Objective: item.Item.Title, Scope: scope,
			Constraints:        workV2RootConstraints(item.Item.ID, item.Item.Kind, language),
			RelevantReferences: references,
			Acceptance:         workV2RootAssignmentAcceptanceForItem(briefItem, language),
		},
		Handoff: s.workV2HandoffInput(ctx, item, previous),
	})
	if openErr == nil && ra.State == orchestrator.AssignmentAwaitingDialog && ra.Executor != nil {
		waiting, err := s.workV2().AwaitAssignmentDialog(ctx, id, app.AwaitDialogV2{
			AssignmentID: assignmentID, RootAssignment: ra.ID, TerminalID: ra.Executor.TerminalID, Actor: actor,
		})
		if err != nil {
			return pending, err
		}
		return waiting, s.fileWorkV2Answer(ctx, waiting, file)
	}
	finished, failure, err := s.finishRootAssignment(ctx, id, assignmentID, actor, ra, openErr, previous, item.Item.Title)
	if err != nil {
		return pending, err
	}
	if failure != "" {
		return finished, &app.WorkError{Status: http.StatusBadGateway, Code: "assignment_failed", Message: failure}
	}
	return finished, s.fileWorkV2Answer(ctx, finished, file)
}

func (s *Server) fileWorkV2Answer(ctx context.Context, view app.WorkV2View, file app.WorkV2Filer) error {
	if file == nil {
		return nil
	}
	k, a, ok := file(view)
	if !ok {
		return nil
	}
	if len(a.Body) == 0 {
		a = store.ReceiptAnswer{Status: http.StatusOK, Body: workV2Answer(s.workV2ItemProjector(ctx)(view))}
	}
	return s.store.CompleteReceipt(ctx, k, a)
}

func (s *Server) finishRootAssignment(ctx context.Context, workID, assignmentID, actor string,
	ra orchestrator.RootAssignment, openErr error, previous work.AssignmentV2, title string) (app.WorkV2View, string, error) {
	failure, resolvedTerminal, resolvedSession := "", "", ""
	if openErr != nil {
		failure = openErr.Error()
	} else if ra.Failure != "" || ra.Executor == nil {
		failure = ra.Failure
		if failure == "" {
			failure = "root assignment opened no Session"
		}
	} else {
		resolvedTerminal = ra.Executor.TerminalID
		for n := 0; n < 20; n++ {
			if sess, findErr := s.actions().Find(ctx, resolvedTerminal); findErr == nil && sess.ConversationID != "" {
				resolvedSession = sess.ConversationID
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if resolvedSession == "" {
			failure = "opened Session has no conversation id yet"
		}
	}
	finished, err := s.workV2().FinishAssignment(ctx, workID, app.FinishAssignmentV2{
		AssignmentID: assignmentID, SessionID: resolvedSession, TerminalID: resolvedTerminal,
		RootAssignment: ra.ID, Failure: failure, Actor: actor,
	})
	if err != nil {
		return app.WorkV2View{}, "", err
	}
	if failure == "" && previous.ID != "" && previous.SessionID != resolvedSession {
		s.tellReleasedOwner(ctx, previous, workID, title)
	}
	return finished, failure, nil
}

func (s *Server) settleAwaitedAssignments(ctx context.Context) {
	if s.broker == nil {
		return
	}
	awaited, err := s.workV2().AwaitedAssignments(ctx)
	if err != nil {
		log.Printf("work v2: the assignments waiting on a dialog could not be read: %v", err)
		return
	}
	for _, a := range awaited {
		ra, err := s.broker.RootAssignmentByID(ctx, a.RootAssignment)
		if err != nil || ra.State == orchestrator.AssignmentAwaitingDialog {
			continue
		}
		item, err := s.workV2().Item(ctx, a.WorkID)
		if err != nil {
			continue
		}
		_, failure, err := s.finishRootAssignment(ctx, a.WorkID, a.ID, a.HumanActor, ra, nil,
			workV2ActiveOwner(item), item.Item.Title)
		switch {
		case err != nil:
			log.Printf("work v2: assignment %s waiting on Root Assignment %s was not settled: %v", a.ID, ra.ID, err)
		case failure != "":
			log.Printf("work v2: assignment %s failed after its dialog: %s", a.ID, failure)
		}
	}
}

func resetConfirmation(counts map[string]int64) string {
	b, _ := json.Marshal(counts)
	sum := sha256.Sum256(append([]byte("clear-work-v1:"), b...))
	return "clear-v1-" + fmt.Sprintf("%d", counts["work"]+counts["board_items"]+counts["backlog"]) + "-" + hex.EncodeToString(sum[:6])
}

func (s *Server) workV2Reset(w http.ResponseWriter, r *http.Request) {
	if !requireLocal(w, r) {
		return
	}
	counts, err := s.store.WorkV1Counts(r.Context())
	if err != nil {
		writeRawRefusal(w, http.StatusServiceUnavailable, "store_unavailable", err.Error())
		return
	}
	confirmation := resetConfirmation(counts)
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{
			"ok": true, "dry_run": true, "counts": counts, "confirmation": confirmation,
			"preserves": []string{"broker tasks", "landings", "root assignments", "session direct to-dos", "work-system v2", "settings", "Git"},
		})
		return
	}
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Preview with GET and clear with POST.")
		return
	}
	var body struct {
		Confirmation string `json:"confirmation"`
	}
	if _, ok := readWorkV2Body(w, r, &body); !ok {
		return
	}
	if body.Confirmation != confirmation {
		writeRefusal(w, http.StatusConflict, "confirmation_mismatch", "The v1 counts changed or the exact dry-run confirmation was not supplied.")
		return
	}
	deleted, err := s.store.ResetWorkV1(r.Context())
	if err != nil {
		writeRawRefusal(w, http.StatusServiceUnavailable, "reset_failed", err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "deleted": deleted})
}
