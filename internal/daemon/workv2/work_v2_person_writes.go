package workv2

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

func (s *workCore) workV2Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := daemonports.RequirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		ProjectID          string                   `json:"project_id"`
		Kind               string                   `json:"kind"`
		Title              string                   `json:"title"`
		Description        string                   `json:"description"`
		AcceptanceCriteria string                   `json:"acceptance_criteria"`
		DeploymentPolicy   string                   `json:"deployment_policy"`
		ReviewRequired     bool                     `json:"review_required"`
		IssueSync          *workv2.IssueSyncRequest `json:"issue_sync"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	catalog := s.Projects(r.Context())
	p, ok := catalog[body.ProjectID]
	if !ok {
		httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, "project_not_found", "Choose a Project from the current Project catalog.")
		return
	}
	target, ok := s.runtime.IssueSyncTarget(w, r, p.Path, body.IssueSync)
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
		answer = workV2Answer(s.ItemWire(catalog, v))
		return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
	})
	if err != nil {
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	if target != nil {
		s.runtime.WakeIssueSync()
	}
	_ = v
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *workCore) workV2Edit(w http.ResponseWriter, r *http.Request, id string, person bool) {
	actor := ""
	if person {
		var ok bool
		actor, ok = daemonports.RequirePersonWorkV2(w, r)
		if !ok {
			return
		}
	} else if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusUnauthorized, "machine_required", "Only an authenticated Session may use this route.")
		return
	}
	var body struct {
		ExpectedVersion    int64   `json:"expected_version"`
		Title              *string `json:"title"`
		Description        *string `json:"description"`
		AcceptanceCriteria *string `json:"acceptance_criteria"`
		Condition          *string `json:"condition"`
		UserAction         *string `json:"user_action"`
		DecisionID         *string `json:"decision_id"`
		// ReviewRequired is the person's alone; the app refuses it from a
		// Session by name rather than as an unknown field.
		ReviewRequired *bool  `json:"review_required"`
		SessionID      string `json:"session_id"`
		// Phase is read only to refuse it by name: a Session that reaches
		// for the edit route to close its item is told where the phase moves.
		Phase json.RawMessage `json:"phase"`
		// Base is the values the person's editor started from; with it the
		// item version no longer refuses an edit of untouched fields.
		Base *struct {
			Title              *string `json:"title"`
			Description        *string `json:"description"`
			AcceptanceCriteria *string `json:"acceptance_criteria"`
			ReviewRequired     *bool   `json:"review_required"`
		} `json:"base"`
		OverwriteConflicts bool `json:"overwrite_conflicts"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	if body.Phase != nil {
		message := "An item's phase is not edited; it moves through the item's own actions."
		if !person {
			message = "An item's phase is not edited; the owning Session moves it with POST /v1/work/v2/agent/items/" +
				id + "/phase (clawdline item phase)."
			httptransport.WriteRawRefusal(w, http.StatusBadRequest, "phase_not_editable", message)
			return
		}
		httptransport.WriteRefusal(w, http.StatusBadRequest, "phase_not_editable", message)
		return
	}
	if !person {
		actor = body.SessionID
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

// agentReviseAcceptance relays one explicit, recent instruction to the live
// owning Root. The app rechecks ownership, freshness against the current
// contract, item version, and instruction intent inside the item transaction.
func (s *workCore) agentReviseAcceptance(w http.ResponseWriter, r *http.Request, id string) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusUnauthorized, "machine_required", "Only an authenticated Session may use this route.")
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
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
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
	itemOf := s.ItemProjector(r.Context())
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

func (s *workCore) workV2PersonAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "This action is made with POST.")
		return
	}
	actor, ok := daemonports.RequirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		ExpectedVersion int64     `json:"expected_version"`
		Mode            string    `json:"mode"`
		TerminalID      string    `json:"terminal_id"`
		Assistant       string    `json:"assistant"`
		Model           string    `json:"model"`
		Persona         string    `json:"persona"`
		Kind            work.Kind `json:"kind"`
		Reason          string    `json:"reason"`
		Note            string    `json:"note"`
		// IssueSync opts the item into issue sync as it is assigned.
		IssueSync *workv2.IssueSyncRequest `json:"issue_sync"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	var target *work.IssueTarget
	if body.IssueSync != nil {
		if action != "assign" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Issue sync is chosen when an item is created or assigned.")
			return
		}
		item, err := s.workV2().Item(r.Context(), id)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		if target, ok = s.runtime.IssueSyncTarget(w, r, item.Item.ProjectPath, body.IssueSync); !ok {
			return
		}
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	itemOf := s.ItemProjector(r.Context())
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
			_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
			daemonports.WriteWorkV2Error(w, readErr)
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
			out, err = s.Assign(r.Context(), id, actor, "", body.ExpectedVersion, body.Mode, body.TerminalID,
				body.Assistant, body.Model, body.Persona, file)
		}
		if err == nil && target != nil {
			s.runtime.WakeIssueSync()
		}
	case "remind":
		out, err = s.Remind(r.Context(), id, body.ExpectedVersion)
		if err == nil {
			answer = workV2Answer(itemOf(out))
			err = s.runtime.Store.Tasks.Receipts.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	if action == "convert" && convertingOwner.ID != "" {
		s.tellFormerOwner(r.Context(), convertingOwner, productcopy.BoardInstruction(s.workV2AgentLanguage(), "converted", map[string]string{"id": id}))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

// Remind retypes one assigned item to its current owning Session. Unlike
// the assignment courtesy brief, this is an explicit person action, so it may
// interrupt a working Session. The assignment's terminal and conversation
// must still agree before any bytes are written: a recycled terminal must not
// receive work that belonged to the Session that used to occupy it.
// Remind sends the current item brief to its existing owner.
func (s *workCore) Remind(ctx context.Context, id string, expected int64) (app.WorkV2View, error) {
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
	sess, findErr := s.runtime.Actions().Find(ctx, active.TerminalID)
	if findErr != nil {
		return app.WorkV2View{}, workV2ReminderError(findErr)
	}
	if sess.ConversationID != active.SessionID {
		return app.WorkV2View{}, &app.WorkError{Status: http.StatusConflict, Code: "assignment_session_changed", Message: "The assigned terminal now belongs to another Session; reassign the item before reminding it."}
	}
	brief := workV2ReminderBrief(item.Item, s.workV2AgentLanguage())
	if _, sendErr := s.runtime.Actions().Send(ctx, active.TerminalID, brief); sendErr != nil {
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

func resetConfirmation(counts map[string]int64) string {
	b, _ := json.Marshal(counts)
	sum := sha256.Sum256(append([]byte("clear-work-v1:"), b...))
	return "clear-v1-" + fmt.Sprintf("%d", counts["work"]+counts["board_items"]+counts["backlog"]) + "-" + hex.EncodeToString(sum[:6])
}

func (s *workCore) workV2Reset(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	counts, err := s.runtime.Store.Work.Board.WorkV1Counts(r.Context())
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "store_unavailable", err.Error())
		return
	}
	confirmation := resetConfirmation(counts)
	if r.Method == http.MethodGet {
		httptransport.WriteJSON(w, map[string]any{
			"ok": true, "dry_run": true, "counts": counts, "confirmation": confirmation,
			"preserves": []string{"broker tasks", "landings", "root assignments", "session direct to-dos", "work-system v2", "settings", "Git"},
		})
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Preview with GET and clear with POST.")
		return
	}
	var body struct {
		Confirmation string `json:"confirmation"`
	}
	if _, ok := daemonports.ReadWorkV2Body(w, r, &body); !ok {
		return
	}
	if body.Confirmation != confirmation {
		httptransport.WriteRefusal(w, http.StatusConflict, "confirmation_mismatch", "The v1 counts changed or the exact dry-run confirmation was not supplied.")
		return
	}
	deleted, err := s.runtime.Store.Work.Board.ResetWorkV1(r.Context())
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "reset_failed", err.Error())
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "deleted": deleted})
}
