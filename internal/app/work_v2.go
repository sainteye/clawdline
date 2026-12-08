package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/workv2"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
)

const (
	WorkV2PageSize = 100
	// WorkV2ListPageLimit keeps the Board's first useful paint bounded; rows
	// beyond it remain available through the list cursor.
	WorkV2ListPageLimit         = 24
	workV2TitleLimit            = workv2.TitleLimit
	workV2DescriptionLimit      = workv2.DescriptionLimit
	workV2UserActionLimit       = 8 << 10
	workV2CompletionReasonLimit = 8 << 10
	directTodoTextLimit         = 8 << 10
	// A Session writes its own to-dos in batches of at most this many rows.
	sessionTodoBatchLimit = 20
	// The delivered, unfinished to-dos one turn receipt lists, and the
	// characters of each one's text it repeats. The rest is a truncated flag.
	reportOpenTodoLimit     = 20
	reportOpenTodoTextLimit = 120
)

type WorkSystemV2 struct {
	Store WorkV2Repository
	Now   func() time.Time
	// GateSettings reads the two global defaults for the first successful
	// assignment in a cycle. It is never consulted by later transitions.
	GateSettings func(context.Context) (WorkV2GateSettings, error)
	// VerificationInvalidator is the transaction-local seam the coordinator
	// slice uses to stale rounds and PASS/override authorization. This core
	// calls it for every acceptance change and completion retraction even when
	// no round store has been installed yet.
	VerificationInvalidator func(*store.WorkV2Tx, work.ItemV2, work.ItemV2, string) error
	// VerificationAuthorizer is the transaction-local seam that a verification
	// coordinator supplies to match a durable PASS to this exact item cycle and
	// acceptance tuple. Free-form Agent evidence never substitutes for it when
	// the cycle's verification gate is on.
	VerificationAuthorizer func(*store.WorkV2Tx, work.ItemV2) error
}

type WorkV2GateSettings struct {
	Planning bool
	Verify   bool
}

func (w *WorkSystemV2) now() time.Time {
	if w.Now != nil {
		return time.Unix(w.Now().Unix(), 0)
	}
	return time.Now().Truncate(time.Second)
}

type WorkV2View struct {
	Item         work.ItemV2
	CardProgress ledger.WorkV2CardProgress
	Assignments  []work.AssignmentV2
	Documents    []work.DocumentV2
	Images       []work.ImageV2
	Steps        []work.StepV2
	StepCounts   ledger.WorkV2StepCounts
	Events       []work.EventV2
	Gate         *contract.WorkGateDetailRead
	GateCompact  *contract.WorkGateCompactRead
	// Claim is the person's message the owning Session claimed the item on,
	// read for a page of items that carries no assignments; a view that
	// carries them answers it from its active assignment instead.
	Claim *work.CreatedViaV2
	// Landings is every landing recorded for the item (ItemLandings), read
	// only for one item; nil on a page of items and on a write's answer.
	Landings []ItemLandingV2
	// IssueLink is the item's issue sync, when it has one (docs/issue-sync.md).
	IssueLink *ledger.IssueLink
	// EffectIDs are durable side effects recorded by this write. They are not
	// part of the work-system response; the transport hands them to the shared
	// outbox runner after the transaction commits.
	EffectIDs []int64
}

type WorkV2Filer func(WorkV2View) (receipt.Key, receipt.Answer, bool)
type TodoV2Filer func(work.DirectTodoV2) (receipt.Key, receipt.Answer, bool)

// agentItemWrite is the state rule every agent write to an item passes: the
// write names the Session it comes from, which the item's history records as
// the actor, and the item is still open. Any Session may write any open item;
// who owns it is the assignment, not a write gate (2026-11-29). A closed item
// is the record a person closed, so changing it starts with a person
// reopening it.
func agentItemWrite(prev work.ItemV2, session, action string) error {
	if strings.TrimSpace(session) == "" {
		return work.RefuseV2Raw("session_required", "Name the Session that wants to "+action+" this item, so its "+
			"history records who did it; `clawdline item` sends this terminal's conversation itself.")
	}
	if prev.Phase.Terminal() {
		return work.RefuseV2Raw("item_terminal", "This item is closed, so nothing was changed; a person reopens it "+
			"before a Session may "+action+" it. See its phase with `clawdline item show "+prev.ID+"`.")
	}
	return nil
}

// revisionRunGate checks the person's message that authorizes an Agent's
// acceptance revision: sent to the relaying Session, newer than the current
// contract, and naming this item's acceptance.
func revisionRunGate(tx *store.WorkV2Tx, prev work.ItemV2, c EditWorkV2) error {
	if c.Person || strings.TrimSpace(prev.AcceptanceCriteria) == "" {
		return work.RefuseV2("acceptance_revision_not_applicable", "This route revises an existing acceptance contract.")
	}
	// The person's message is the authority, so it must have been
	// sent to the Session relaying it; that Session need not own
	// the item (2026-11-29).
	if err := work.RelayTo(*c.RevisionRun, c.OwnerSession, time.Time{}); err != nil {
		return relayRefusal(err)
	}
	acceptanceAt, err := tx.Items().AcceptanceChangedAt(prev)
	if err != nil {
		return workV2Error(http.StatusServiceUnavailable, "acceptance_history_unavailable", "The current acceptance version's source could not be checked; nothing changed.")
	}
	if !c.RevisionRun.At.After(acceptanceAt) {
		return work.RefuseV2("run_before_acceptance", "That message predates the current acceptance state; ask the person for a new instruction.")
	}
	owned, err := tx.Items().ActiveOwnedItemCount(prev.OwnerSession)
	if err != nil {
		return err
	}
	// "this Issue" names the item only for its owner, and only while
	// the owner holds one; any other Session's message names it.
	implicit := owned == 1 && c.OwnerSession == prev.OwnerSession
	if !work.AcceptanceRevisionInstruction(c.RevisionRun.Excerpt, prev.ID, prev.Title, implicit) {
		return work.RefuseV2("run_not_acceptance_instruction", "That message does not explicitly identify this item's acceptance revision.")
	}
	return nil
}

// agentEdit is agentItemWrite for Edit, which a person's editor also uses.
func agentEdit(prev work.ItemV2, c EditWorkV2) error {
	if c.Person {
		return nil
	}
	return agentItemWrite(prev, c.OwnerSession, "edit")
}

// evidenceUnknown is the evidence_unknown refusal: a bound task whose record
// cannot be decoded holds a landing that cannot be told from no landing.
func evidenceUnknown(taskID string) error {
	return work.RefuseV2Raw("evidence_unknown", "Broker task "+taskID+", bound to this item, has a record that cannot "+
		"be read, so its landing cannot be told from no landing and nothing was changed. Inspect it with "+
		"`clawdline task show "+taskID+"`; the item moves once that record reads again.")
}

// unreadableTask is the id of the first bound task whose record does not
// decode, for the refusal that names it.
func unreadableTask(rows []ledger.BrokerRow) string {
	for _, row := range rows {
		if _, err := brokerstate.Decode(row.Record); err != nil {
			return row.ID
		}
	}
	return "<task id>"
}

// documentsFull is the documents_full refusal: the limit, that nothing was
// written, and how to write the same document without needing a new place.
func documentsFull(id, role string) error {
	return workV2ErrorRaw(http.StatusInsufficientStorage, "documents_full", DocumentsFullMessage(id, role))
}

// DocumentsFullMessage names the per-item limit and the two writes it never
// refuses. The refused title is new to the item, so the command quotes a
// placeholder for one already there rather than a write that would be refused
// again.
func DocumentsFullMessage(id, role string) string {
	return fmt.Sprintf("This item already holds %d documents, the most it keeps, so nothing was written. "+
		"A completion_report is always accepted, and writing a document again with the role and title of one "+
		"already on the item revises it in place instead of adding one. `clawdline item show %s` lists the "+
		"documents; revise one with `clawdline item doc %s --role %s --title \"<its title>\" --body-file <file>`, "+
		"or delete one no longer needed, such as a superseded plan, with `clawdline item doc-delete %s <doc id>`.",
		store.WorkV2DocumentLimit, id, id, role, id)
}

func workV2Error(status int, code, message string) error {
	return &WorkError{Status: status, Code: code, Message: message}
}

func workV2ErrorRaw(status int, code, message string) error {
	return &WorkError{Status: status, Code: code, Message: message, RawMessage: true}
}

func mapWorkV2Error(err error) error {
	var typed *WorkError
	if errors.As(err, &typed) {
		return typed
	}
	var policy *workv2.PolicyError
	if errors.As(err, &policy) {
		return &WorkError{
			Status:     policy.Status,
			Code:       policy.Code,
			Message:    policy.Message,
			RawMessage: policy.RawMessage,
			Fields:     policy.Fields,
		}
	}
	var refusal work.RefusalV2
	if errors.Is(err, ledger.ErrIssueLinkMoved) {
		return workV2Error(http.StatusConflict, "issue_sync_already_linked", "This item's issue already exists in another tracker.")
	}
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		if refusal.RawMessage {
			return workV2ErrorRaw(http.StatusConflict, refusal.Code, refusal.Message)
		}
		return workV2Error(http.StatusConflict, refusal.Code, refusal.Message)
	case errors.Is(err, ledger.ErrNoWorkV2):
		return workV2Error(http.StatusNotFound, "work_not_found", "No work item has that id.")
	case errors.Is(err, ledger.ErrConflict):
		return workV2Error(http.StatusConflict, "version_conflict", "The item changed; reread it before writing.")
	case errors.Is(err, ledger.ErrWorkV2Full), errors.Is(err, ledger.ErrPlanningV2Full):
		return workV2Error(http.StatusInsufficientStorage, "work_full", "The work-system capacity is full; nothing was evicted.")
	case errors.Is(err, ledger.ErrDirectTodoFull):
		return workV2Error(http.StatusInsufficientStorage, "direct_todos_full", "This Session holds as many direct to-dos as it keeps.")
	case errors.Is(err, ledger.ErrDirectTodoImagesFull):
		return workV2Error(http.StatusInsufficientStorage, "images_full", "This Session to-do already has six reference images.")
	case errors.Is(err, ledger.ErrDirectTodoImageBytesFull):
		return workV2Error(http.StatusInsufficientStorage, "image_bytes_full", "Session-to-do reference-image storage is full; nothing was evicted.")
	case errors.Is(err, ledger.ErrWorkV2DocsFull):
		return documentsFull("<item id>", "<role>")
	case errors.Is(err, ledger.ErrWorkV2ImagesFull):
		return workV2Error(http.StatusInsufficientStorage, "images_full", "This item already has six reference images.")
	case errors.Is(err, ledger.ErrWorkV2ImageBytesFull):
		return workV2Error(http.StatusInsufficientStorage, "image_bytes_full", "Reference-image storage is full; nothing was evicted.")
	case errors.Is(err, ledger.ErrRootLandingsFull):
		return workV2Error(http.StatusInsufficientStorage, "landings_full", "This item holds as many root landings as it keeps; nothing was evicted.")
	case errors.Is(err, ledger.ErrWorkV2StepsFull):
		return workV2Error(http.StatusInsufficientStorage, "steps_full", "This item holds as many subtasks as it keeps.")
	case errors.Is(err, ledger.ErrWorkV2ProposalsFull):
		return workV2Error(http.StatusTooManyRequests, "proposals_full", "The proposal inbox is full; no proposal was dropped.")
	case errors.Is(err, ledger.ErrWorkGateRoundsFull):
		return workV2Error(http.StatusInsufficientStorage, "verification_rounds_full",
			"Verification round detail is full; export eligible closed evidence and confirm its manifest before purging it.")
	case errors.Is(err, ledger.ErrWorkGateActive):
		return workV2Error(http.StatusConflict, "verification_round_active", "This item already has a queued or running verification round.")
	case errors.Is(err, ledger.ErrWorkGateEscalated):
		return workV2Error(http.StatusConflict, "verification_escalated", "Resolve the current verification escalation before starting another round.")
	case errors.Is(err, receipt.ErrBusy):
		return workV2Error(http.StatusServiceUnavailable, "store_busy", "The store is busy; nothing was changed.")
	}
	return workV2ErrorRaw(http.StatusServiceUnavailable, "store_unavailable", err.Error())
}

type NewWorkV2 struct {
	ProjectID          string
	ProjectPath        string
	Kind               work.Kind
	Title              string
	Description        string
	AcceptanceCriteria string
	DeploymentPolicy   work.DeploymentPolicy
	// ReviewRequired is the person's "Needs independent review" switch; only
	// the person's create route carries it, and only a Feature takes true.
	ReviewRequired bool
	Actor          string
	// IssueTarget opts the new item into issue sync (docs/issue-sync.md).
	// The transport resolves it and checks the authorization first.
	IssueTarget *work.IssueTarget
}

func validateWorkV2Acceptance(criteria string) error {
	return mapWorkV2Error(workv2.ValidateAcceptance(criteria))
}

func (w *WorkSystemV2) currentGateSettings(ctx context.Context) (WorkV2GateSettings, error) {
	if w.GateSettings == nil {
		return WorkV2GateSettings{Planning: true}, nil
	}
	g, err := w.GateSettings(ctx)
	if err != nil {
		return WorkV2GateSettings{}, workV2Error(http.StatusServiceUnavailable, "settings_unavailable",
			"The planning and verification settings could not be read; nothing was assigned.")
	}
	return g, nil
}

func captureWorkV2Gates(i *work.ItemV2, g WorkV2GateSettings, at time.Time) error {
	if !i.HasGateSnapshot() {
		i.GateSnapshotCycle, i.PlanningGate, i.VerifyGate = i.Cycle, g.Planning, g.Verify
		i.GateSnapshotAt = at
	}
	return nil
}

// InvalidateVerificationAuthorization is the application-side hook every
// acceptance change or completion retraction crosses in the item's own
// transaction. The store seam is always called; the optional coordinator
// callback lets a later slice add its aggregate work without weakening this
// core's atomicity.
func (w *WorkSystemV2) InvalidateVerificationAuthorization(tx *store.WorkV2Tx, prev, next work.ItemV2, reason string) error {
	if err := tx.Gates().InvalidateWorkV2VerificationAuthorization(prev, next, reason); err != nil {
		return err
	}
	if w.VerificationInvalidator != nil {
		return w.VerificationInvalidator(tx, prev, next, reason)
	}
	return nil
}

func (w *WorkSystemV2) authorizeVerification(tx *store.WorkV2Tx, item work.ItemV2) (ledger.WorkGateAuthorization, error) {
	if !item.VerifyGate {
		return ledger.WorkGateAuthorization{}, nil
	}
	if w.VerificationAuthorizer == nil {
		a, err := tx.Gates().WorkGateAuthorization(item)
		if err == nil {
			return a, nil
		}
		if errors.Is(err, sql.ErrNoRows) {
			return ledger.WorkGateAuthorization{}, work.RefuseV2("verification_authorization_required",
				"This cycle requires an independent PASS or reasoned override for its exact candidate and acceptance criteria before merging.")
		}
		return ledger.WorkGateAuthorization{}, err
	}
	if err := w.VerificationAuthorizer(tx, item); err != nil {
		return ledger.WorkGateAuthorization{}, err
	}
	return tx.Gates().WorkGateAuthorization(item)
}

// PreviewAssignment returns the gate facts a presently unsnapshotted item
// would capture. The new-Session transport uses it to compose the Root
// Assignment and to refuse missing criteria before opening any external tab;
// the successful FinishAssignment remains the only durable write.
func (w *WorkSystemV2) PreviewAssignment(ctx context.Context, item work.ItemV2) (work.ItemV2, error) {
	if item.HasGateSnapshot() {
		return item, nil
	}
	gates, err := w.currentGateSettings(ctx)
	if err != nil {
		return work.ItemV2{}, err
	}
	if err := captureWorkV2Gates(&item, gates, w.now()); err != nil {
		return work.ItemV2{}, mapWorkV2Error(err)
	}
	return item, nil
}

func validateWorkV2Text(title, description string) error {
	return mapWorkV2Error(workv2.ValidateText(title, description))
}

func payload(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (w *WorkSystemV2) Create(ctx context.Context, n NewWorkV2, file WorkV2Filer) (WorkV2View, error) {
	n.ProjectID, n.ProjectPath = strings.TrimSpace(n.ProjectID), strings.TrimSpace(n.ProjectPath)
	n.Title, n.Description = strings.TrimSpace(n.Title), strings.TrimSpace(n.Description)
	if n.DeploymentPolicy == "" {
		n.DeploymentPolicy = work.DeployAgentDecides
	}
	if err := validateWorkV2Text(n.Title, n.Description); err != nil {
		return WorkV2View{}, err
	}
	if err := validateWorkV2Acceptance(n.AcceptanceCriteria); err != nil {
		return WorkV2View{}, err
	}
	now := w.now()
	i := work.ItemV2{ID: newWorkID(), ProjectID: n.ProjectID, ProjectPath: n.ProjectPath, Kind: n.Kind,
		Title: n.Title, Description: n.Description, Phase: work.PhaseCreated,
		DeploymentPolicy: n.DeploymentPolicy, ReviewRequired: n.ReviewRequired, CreatedBy: n.Actor, CreatedAt: now,
		UpdatedAt: now, Cycle: 1, Version: 1}
	work.SetAcceptance(&i, n.AcceptanceCriteria)
	if err := work.ValidateNewV2(i); err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	v := WorkV2View{Item: i, Assignments: []work.AssignmentV2{}, Documents: []work.DocumentV2{}, Images: []work.ImageV2{},
		Steps: []work.StepV2{}, Events: []work.EventV2{}}
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if existing, ok, err := tx.Items().PristineEquivalentItem(i); err != nil {
			return err
		} else if ok {
			v.Item = existing
			if n.IssueTarget != nil {
				if err := tx.Issues().LinkIssue(existing, *n.IssueTarget, n.Actor, now); err != nil {
					return err
				}
				v.IssueLink = &ledger.IssueLink{WorkID: existing.ID, Target: *n.IssueTarget}
			}
			if file != nil {
				if k, a, complete := file(v); complete {
					return tx.CompleteReceipt(k, a)
				}
			}
			return nil
		}
		if err := tx.Items().CreateItem(i, n.Actor, payload(map[string]any{"project_id": i.ProjectID, "kind": i.Kind,
			"review_required": i.ReviewRequired})); err != nil {
			return err
		}
		if n.IssueTarget != nil {
			if err := tx.Issues().LinkIssue(i, *n.IssueTarget, n.Actor, now); err != nil {
				return err
			}
			v.IssueLink = &ledger.IssueLink{WorkID: i.ID, Target: *n.IssueTarget}
		}
		if file != nil {
			if k, a, ok := file(v); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return v, mapWorkV2Error(err)
}

func (w *WorkSystemV2) Item(ctx context.Context, id string) (WorkV2View, error) {
	i, err := w.Store.WorkV2Item(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	a, err := w.Store.WorkV2Assignments(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	d, err := w.Store.WorkV2Documents(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	images, err := w.Store.WorkV2Images(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	steps, err := w.Store.WorkV2Steps(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	events, err := w.Store.WorkV2Events(ctx, id, 0, WorkV2PageSize)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	progress, err := w.Store.WorkV2CardProgress(ctx, []string{id})
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	gate, err := w.Store.WorkGateDetail(ctx, i)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	landings, err := w.readItemLandings(ctx, i)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	links, err := w.Store.IssueLinks(ctx, []string{id})
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	v := WorkV2View{Item: i, Assignments: a, Documents: d, Images: images, Steps: steps, StepCounts: stepCountsOf(steps), Events: events,
		CardProgress: progress[id], Landings: landings, Gate: &gate}
	if link, ok := links[id]; ok {
		v.IssueLink = &link
	}
	return v, nil
}

func (w *WorkSystemV2) pageViews(ctx context.Context, items []work.ItemV2, includeClaims, details bool) ([]WorkV2View, error) {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	readRelations := w.Store.WorkV2Relations
	if !details {
		readRelations = w.Store.WorkV2CardRelations
	}
	relations, err := readRelations(ctx, ids)
	if err != nil {
		return nil, mapWorkV2Error(err)
	}
	gates, err := w.Store.WorkGateCompactDetails(ctx, items)
	if err != nil {
		return nil, mapWorkV2Error(err)
	}
	links, err := w.Store.IssueLinks(ctx, ids)
	if err != nil {
		return nil, mapWorkV2Error(err)
	}
	out := make([]WorkV2View, 0, len(items))
	for _, item := range items {
		view := WorkV2View{Item: item, Documents: relations.Documents[item.ID], Images: relations.Images[item.ID],
			CardProgress: relations.Progress[item.ID], Steps: relations.Steps[item.ID], StepCounts: relations.StepCounts[item.ID]}
		if includeClaims {
			view.Claim = relations.Claims[item.ID]
		}
		if compact, ok := gates[item.ID]; ok {
			view.GateCompact = &compact
		}
		if link, ok := links[item.ID]; ok {
			view.IssueLink = &link
		}
		out = append(out, view)
	}
	return out, nil
}

func (w *WorkSystemV2) List(ctx context.Context, project, owner, status, search string) ([]WorkV2View, bool, error) {
	if status != "open" && status != "done" && status != "all" {
		return nil, false, workV2Error(http.StatusBadRequest, "invalid_status", "Status is open, done or all.")
	}
	items, truncated, err := w.Store.WorkV2Items(ctx, project, owner, status, search, WorkV2PageSize)
	if err != nil {
		return nil, false, mapWorkV2Error(err)
	}
	out, err := w.pageViews(ctx, items, true, true)
	if err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

type WorkV2ListPage struct {
	Rows []WorkV2View
	Next string
}

type workV2ListCursor struct {
	UpdatedAt int64  `json:"updated_at"`
	ID        string `json:"id"`
}

func encodeWorkV2ListCursor(i work.ItemV2) string {
	b, _ := json.Marshal(workV2ListCursor{UpdatedAt: i.UpdatedAt.Unix(), ID: i.ID})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeWorkV2ListCursor(raw string) (workV2ListCursor, error) {
	if raw == "" {
		return workV2ListCursor{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return workV2ListCursor{}, workV2Error(http.StatusBadRequest, "bad_cursor", "The Board page cursor is not valid.")
	}
	var cursor workV2ListCursor
	if json.Unmarshal(b, &cursor) != nil || cursor.UpdatedAt <= 0 || len(cursor.ID) != 36 {
		return workV2ListCursor{}, workV2Error(http.StatusBadRequest, "bad_cursor", "The Board page cursor is not valid.")
	}
	return cursor, nil
}

// ListPage is the Console Board's bounded read. The older List method remains
// the complete 100-row projection used by Session ownership and internal
// reconciliation; paging the person's screen must not silently page those.
func (w *WorkSystemV2) ListPage(ctx context.Context, project, status, search, rawCursor string) (WorkV2ListPage, error) {
	return w.listPage(ctx, project, status, search, rawCursor, true)
}

// ListCardsPage shares paging and full-source search with ListPage, without detail relations.
func (w *WorkSystemV2) ListCardsPage(ctx context.Context, project, status, search, rawCursor string) (WorkV2ListPage, error) {
	return w.listPage(ctx, project, status, search, rawCursor, false)
}

func (w *WorkSystemV2) listPage(ctx context.Context, project, status, search, rawCursor string, details bool) (WorkV2ListPage, error) {
	if status != "open" && status != "done" && status != "all" {
		return WorkV2ListPage{}, workV2Error(http.StatusBadRequest, "invalid_status", "Status is open, done or all.")
	}
	cursor, err := decodeWorkV2ListCursor(rawCursor)
	if err != nil {
		return WorkV2ListPage{}, err
	}
	items, truncated, err := w.Store.WorkV2ItemsPage(ctx, project, "", status, search,
		cursor.UpdatedAt, cursor.ID, WorkV2ListPageLimit)
	if err != nil {
		return WorkV2ListPage{}, mapWorkV2Error(err)
	}
	rows, err := w.pageViews(ctx, items, true, details)
	if err != nil {
		return WorkV2ListPage{}, err
	}
	page := WorkV2ListPage{Rows: rows}
	if truncated && len(items) > 0 {
		page.Next = encodeWorkV2ListCursor(items[len(items)-1])
	}
	return page, nil
}

func (w *WorkSystemV2) RecentlyCompleted(ctx context.Context, session string) ([]WorkV2View, bool, error) {
	items, truncated, err := w.Store.CompletedWorkV2ForSession(ctx, session, WorkV2PageSize)
	if err != nil {
		return nil, false, mapWorkV2Error(err)
	}
	out, err := w.pageViews(ctx, items, false, true)
	if err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

type AddImageV2 struct {
	ExpectedVersion int64
	Title           string
	Data            []byte
	// MediaType is what Normalize wrote Data as: image/png or image/jpeg.
	MediaType string
	Width     int
	Height    int
	Position  int64
	Actor     string
}

// referenceMediaType is a media type a reference image is stored in: what
// Normalize writes, and nothing else.
func referenceMediaType(t string) bool {
	return workv2.AllowedReferenceMediaType(t)
}

// AddImage stores a person-supplied reference. Sessions can read references
// with the item, but only a person route can call this command.
func (w *WorkSystemV2) AddImage(ctx context.Context, id string, c AddImageV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if prev.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "Reopen terminal work before changing its reference images.")
		}
		c.Title = strings.TrimSpace(c.Title)
		if c.Title == "" {
			c.Title = "reference image"
		}
		if len(c.Title) > workV2TitleLimit {
			return work.RefuseV2("image_title_too_large", "A reference-image title is at most 240 bytes.")
		}
		if len(c.Data) == 0 || c.Width <= 0 || c.Height <= 0 || !referenceMediaType(c.MediaType) {
			return work.RefuseV2("invalid_image", "A reference image needs normalized PNG or JPEG pixels.")
		}
		now := w.now()
		image := work.ImageV2{ID: newWorkID(), WorkID: id, Title: c.Title, MediaType: c.MediaType,
			ByteCount: int64(len(c.Data)), Width: c.Width, Height: c.Height, Position: c.Position,
			CreatedBy: c.Actor, CreatedAt: now}
		if err := tx.Documents().AddImage(image, c.Data); err != nil {
			return err
		}
		next := prev
		next.UpdatedAt = now
		if err := tx.Items().PutItem(prev, next, "image.added", c.Actor, payload(map[string]any{
			"image_id": image.ID, "title": image.Title, "byte_count": image.ByteCount,
			"width": image.Width, "height": image.Height})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Images: []work.ImageV2{image}}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func (w *WorkSystemV2) DeleteImage(ctx context.Context, id, imageID string, expected int64, actor string, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		if prev.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "Reopen terminal work before changing its reference images.")
		}
		image, err := tx.Documents().Image(imageID)
		if err != nil || image.WorkID != id {
			return work.RefuseV2("image_not_found", "No such reference image belongs to this item.")
		}
		if err := tx.Documents().DeleteImage(imageID); err != nil {
			return err
		}
		next := prev
		next.UpdatedAt = w.now()
		if err := tx.Items().PutItem(prev, next, "image.deleted", actor, payload(map[string]string{"image_id": imageID})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}
