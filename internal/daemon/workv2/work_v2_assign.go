package workv2

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// checkWorkV2Persona refuses a persona an assignment cannot carry: one on an
// existing Session, whose system prompt was fixed when it opened, and a name
// the catalog does not have. An empty persona is none, which every mode
// accepts. A mode that is neither choice is left to the refusal that names
// the two choices.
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

// workV2ParentOf is the Epic an item was broken out of, when it has one and
// it can be read.
func (s *workCore) workV2ParentOf(ctx context.Context, item work.ItemV2) (work.ItemV2, bool) {
	if item.ParentID == "" {
		return work.ItemV2{}, false
	}
	parent, err := s.workV2().Item(ctx, item.ParentID)
	return parent.Item, err == nil
}

// Assign is assignWorkV2 made by the owner Session of the item's
// parent Epic when epicOwner names it (the owner check is inside the
// assignment's transaction), and by a person when it is empty.
// Assign assigns an item, then delivers its brief to the chosen Session when possible.
func (s *workCore) Assign(ctx context.Context, id, actor, epicOwner string, expected int64,
	mode, terminalID, assistant, model, personaID string, file app.WorkV2Filer) (app.WorkV2View, error) {
	return s.assignWorkV2Via(ctx, id, actor, epicOwner, expected, mode, terminalID, assistant, model, personaID, nil, file)
}

// assignWorkV2Via is Assign on the person's message when claim names
// it (app.RunAssignment): a Session handing an ordinary item to a new
// Session. Its checks run inside the assignment's transaction.
func (s *workCore) assignWorkV2Via(ctx context.Context, id, actor, epicOwner string, expected int64,
	mode, terminalID, assistant, model, personaID string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	if err := checkWorkV2Persona(mode, personaID); err != nil {
		return app.WorkV2View{}, err
	}
	language := s.workV2AgentLanguage()
	if mode == "existing_session" {
		return s.assignWorkV2ExistingSession(ctx, id, actor, epicOwner, expected, terminalID, language, claim, file)
	}
	if mode != "new_session" || s.runtime.Broker == nil {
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

func (s *workCore) assignWorkV2ExistingSession(ctx context.Context, id, actor, epicOwner string, expected int64,
	terminalID, language string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	sess, err := s.runtime.Actions().Find(ctx, terminalID)
	if err != nil {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable", Message: err.Error()}
	}
	item, err := s.workV2().Item(ctx, id)
	if err != nil {
		return app.WorkV2View{}, err
	}
	if !daemonports.SessionInWorkProject(sess, item.Item) {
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
	// The assignment itself is the durable delivery: it appears in the
	// Session's assigned-item projection immediately. Typing is only a
	// courtesy when a fresh reading still says idle. Working, waiting and
	// unknown rows pull their to-do list after their present turn.
	brief := workV2AssignmentBriefForItem(assigned.Item, language)
	if previous.ID != "" {
		brief = workV2ReassignmentBriefForItem(assigned.Item, language)
		s.tellReleasedOwner(ctx, previous, id, item.Item.Title)
	}
	if parent, ok := s.workV2ParentOf(ctx, item.Item); ok {
		brief += " " + workV2ParentNote(parent, language)
	}
	if _, sendErr := s.runtime.Actions().SendIfIdle(ctx, sess.ID, brief); sendErr != nil {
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
			if err := s.runtime.Store.Tasks.Receipts.CompleteReceipt(ctx, k, a); err != nil {
				return assigned, err
			}
		}
	}
	return assigned, nil
}

func (s *workCore) formatWorkV2RootScope(ctx context.Context, id string, item work.ItemV2, previous work.AssignmentV2, language string) (string, string) {
	scope := item.Description
	if previous.ID != "" {
		scope = workV2TakeoverNote(item.Phase, language) + "\n\n" + scope
	}
	references := "Board item: " + item.ID
	if parent, ok := s.workV2ParentOf(ctx, item); ok {
		scope = workV2ParentNote(parent, language) + "\n\n" + scope
		references += "; parent Epic: " + parent.ID
	}
	if len(scope) > dispatchsvc.AssignmentFieldLimit() {
		continuation := "\n\nThe description continues on Board item " + id + "; read it in full before planning."
		cut := dispatchsvc.AssignmentFieldLimit() - len(continuation)
		for !utf8.RuneStart(scope[cut]) {
			cut--
		}
		scope = scope[:cut] + continuation
	}
	return scope, references
}

func (s *workCore) assignWorkV2NewSession(ctx context.Context, id, actor, epicOwner string, expected int64,
	assistant, model, personaID, language string, claim *work.CreatedViaV2, file app.WorkV2Filer) (app.WorkV2View, error) {
	// The person picks the assistant; an older console that sends none still
	// gets Codex. The default is applied before the record is written so the
	// assignment names the assistant that was actually opened.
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
		snapshot, err := s.runtime.ResolveSquadLaunch(ctx, personaID, item.Item.ProjectPath)
		if err != nil {
			if errors.Is(err, daemonports.ErrSquadLaunchDefinition) {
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
	openRoot := s.openRootAssignment
	if openRoot == nil {
		openRoot = s.runtime.Broker.Coordination.OpenRootAssignment
	}
	ra, _, openErr := openRoot(ctx, requestID, brokerstate.RootAssignmentRequest{
		RequestID: requestID, Assistant: assistant, Model: model, Persona: personaID, ProjectDir: item.Item.ProjectPath,
		Label: item.Item.Title, Assignment: orchmodel.Assignment{
			Objective: item.Item.Title, Scope: scope,
			Constraints:        workV2RootConstraints(item.Item.ID, item.Item.Kind, language),
			RelevantReferences: references,
			Acceptance:         workV2RootAssignmentAcceptanceForItem(briefItem, language),
		},
		Handoff: s.workV2HandoffInput(ctx, item, previous),
	})
	if openErr == nil && ra.State == orchmodel.AssignmentAwaitingDialog && ra.Executor != nil {
		// Its first screen was a question only the person may answer: the
		// assignment stays pending and the item asks them to answer it, and the
		// broker's beat finishes it either way (SettleAwaitedAssignments).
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
	// File the answer after the external root was opened and the local owner is durable.
	return finished, s.fileWorkV2Answer(ctx, finished, file)
}

// fileWorkV2Answer completes the request's receipt with the item as it now is.
func (s *workCore) fileWorkV2Answer(ctx context.Context, view app.WorkV2View, file app.WorkV2Filer) error {
	if file == nil {
		return nil
	}
	k, a, ok := file(view)
	if !ok {
		return nil
	}
	if len(a.Body) == 0 {
		a = receipt.Answer{Status: http.StatusOK, Body: workV2Answer(s.ItemProjector(ctx)(view))}
	}
	return s.runtime.Store.Tasks.Receipts.CompleteReceipt(ctx, k, a)
}

// finishRootAssignment settles a pending new-Session assignment from the
// Feature Root opened for it: active on the Session it opened, or failed
// saying why. The failure is also returned, empty when it became active.
func (s *workCore) finishRootAssignment(ctx context.Context, workID, assignmentID, actor string,
	ra orchmodel.RootAssignment, openErr error, previous work.AssignmentV2, title string) (app.WorkV2View, string, error) {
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
			if sess, findErr := s.runtime.Actions().Find(ctx, resolvedTerminal); findErr == nil && sess.ConversationID != "" {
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

// SettleAwaitedAssignments finishes every Board assignment whose Feature Root
// was left at a dialog and has since been briefed or failed. The broker's beat
// asks for it when it settles such a Root, and the daemon once when it starts,
// for a Root settled while nothing was listening. An assignment another sweep
// finished first is refused by FinishAssignment and left alone.
// SettleAwaitedAssignments reconciles Board assignments that paused on a launch dialog.
func (s *workCore) SettleAwaitedAssignments(ctx context.Context) {
	if s.runtime.Broker == nil {
		return
	}
	awaited, err := s.workV2().AwaitedAssignments(ctx)
	if err != nil {
		log.Printf("work v2: the assignments waiting on a dialog could not be read: %v", err)
		return
	}
	for _, a := range awaited {
		ra, err := s.runtime.Broker.Coordination.RootAssignmentByID(ctx, a.RootAssignment)
		if err != nil || ra.State == orchmodel.AssignmentAwaitingDialog {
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
