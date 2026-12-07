package dispatchsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	personas "github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/project"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// ScopeRootAssignments is the receipt scope of the route (D03).
const ScopeRootAssignments = "orchestrator.root_assignments"

// AssignmentFieldLimit is the byte limit for each Root Assignment field.
func AssignmentFieldLimit() int { return brokerstate.AssignmentFieldLimit }

// AssignmentLabelLimit is the existing byte limit for a Root's visible label.
func AssignmentLabelLimit() int { return brokerstate.AssignmentLabelLimit }

// PersonaDir is where the daemon wrote the persona texts every launch names.
func (b *Coordination) PersonaDir() string { return personas.Dir(b.tasks.Dir) }

// MemoryFor is the shared memory a session launched in dir is given.
func (b *Coordination) MemoryFor(dir string) string {
	if b.host.Launch == nil {
		return ""
	}
	return b.host.Launch.Memory(dir)
}

// AssignmentRoot is where Feature Roots' briefs are written.
func (b *Coordination) AssignmentRoot() string { return filepath.Join(b.tasks.Dir, "root-assignments") }

func badAssignment(message string) error {
	return brokerstate.Refuse(http.StatusUnprocessableEntity, "bad_root_assignment", message)
}

func badAssignmentRaw(message string) error {
	return brokerstate.RefuseRaw(http.StatusUnprocessableEntity, "bad_root_assignment", message)
}

// validateAssignment is the closed body's checks, in the Swift app's order.
func validateAssignment(req brokerstate.RootAssignmentRequest) error {
	if !brokerstate.UuidShape.MatchString(req.RequestID) {
		return badAssignment("request_id must be a lowercase UUID.")
	}
	if !session.KnownAssistant(req.Assistant) {
		return badAssignment("assistant must be claude, codex, antigravity or grok.")
	}
	if req.Model != "" && req.Model != "default" && !modelName(req.Model) {
		return badAssignment("model must be \"default\" or a model name.")
	}
	if !filepath.IsAbs(req.ProjectDir) || !brokerstate.DirExists(req.ProjectDir) {
		return badAssignment("project_dir must be an absolute path to an existing directory.")
	}
	if req.Persona != "" {
		_, builtin := personas.Known(req.Persona)
		if !builtin && !squad.ValidCustomID(req.Persona) {
			return badAssignmentRaw("persona must be one of: " + strings.Join(personas.IDs(), ", ") + ".")
		}
	}
	label := strings.TrimSpace(req.Label)
	if label == "" || len(req.Label) > brokerstate.AssignmentLabelLimit {
		return badAssignment("label must be 1–200 bytes and not blank.")
	}
	total := 0
	for name, v := range map[string]string{
		"objective": req.Assignment.Objective, "scope": req.Assignment.Scope,
		"constraints": req.Assignment.Constraints, "relevant_references": req.Assignment.RelevantReferences,
		"acceptance": req.Assignment.Acceptance,
	} {
		if strings.TrimSpace(v) == "" || len(v) > brokerstate.AssignmentFieldLimit || strings.ContainsRune(v, 0) {
			return badAssignmentRaw("assignment." + name + " must be 1–8192 bytes, not blank, with no NUL.")
		}
		total += len(v)
	}
	if total > brokerstate.AssignmentTotalLimit {
		return badAssignment("The assignment is at most 32768 bytes altogether.")
	}
	return nil
}

// AssignmentBrief is the file a Feature Root is told to read first.
//
// Every brief ends in HOW TO WORK: the guide part that is its whole ordinary
// path. Investigation and implementation stay with the owning Session by
// default; a child is a deliberate exception with a concrete reason.
//
// With a persona, a PERSONA section names it and the file its definition is
// in: the session was launched with that file already in its system prompt,
// and the section says so where the rest of its brief is.
func AssignmentBrief(id string, a brokerstate.Assignment, persona, personaFile string, language ...string) string {
	tag := "en"
	if len(language) != 0 {
		tag = language[0]
	}
	var sb strings.Builder
	sb.WriteString(productcopy.BoardInstruction(tag, "root_intro", map[string]string{"id": id}))
	for _, s := range []struct{ head, body string }{
		{"OBJECTIVE", a.Objective}, {"SCOPE", a.Scope}, {"CONSTRAINTS", a.Constraints},
		{"RELEVANT REFERENCES", a.RelevantReferences}, {"ACCEPTANCE", a.Acceptance},
	} {
		sb.WriteString(s.head + "\n" + strings.TrimSpace(s.body) + "\n\n")
	}
	sb.WriteString(productcopy.BoardInstruction(tag, "root_work", nil) + "\n\n")
	if p, ok := personas.Known(persona); ok {
		sb.WriteString(productcopy.BoardInstruction(tag, "root_persona", map[string]string{"name": p.Name.En, "id": p.ID, "path": personaFile}))
	}
	return sb.String()
}

// withHandoff puts the HANDOFF section before OBJECTIVE, so it is the first
// thing the Feature Root reads after who it is.
func withHandoff(brief, section string) string {
	return strings.Replace(brief, "\nOBJECTIVE\n", "\n"+section+"OBJECTIVE\n", 1)
}

// AssignmentLine is the one line typed into the Feature Root. The five
// sections are in the file it names rather than typed: a multi-line paste is
// the terminal write most likely to be split by a composer, and a Feature Root
// briefed with half its acceptance is worse than one told where the whole of
// it is.
func AssignmentLine(id, path string, language ...string) string {
	tag := "en"
	if len(language) != 0 {
		tag = language[0]
	}
	return productcopy.BoardInstruction(tag, "root_line", map[string]string{"id": id, "path": path})
}

// AssignmentDigest is the request as its receipt keeps it: the canonical
// body, so the same assignment resent is recognised and a different one under
// the same request_id is refused.
func AssignmentDigest(req brokerstate.RootAssignmentRequest) string {
	// Display appearance is recorded at first admission and does not alter
	// whether a retry matches an earlier receipt (including pre-appearance rows).
	if req.BotOwner != nil && req.BotOwner.BotAppearance != (pa.Appearance{}) {
		owner := *req.BotOwner
		owner.BotAppearance = pa.Appearance{}
		req.BotOwner = &owner
	}
	body, _ := json.Marshal(req)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// OpenRootAssignment is the route. key is the Idempotency-Key header, which
// must be the request_id.
func (b *Coordination) OpenRootAssignment(ctx context.Context, key string, req brokerstate.RootAssignmentRequest) (brokerstate.RootAssignment, bool, error) {
	if err := validateAssignment(req); err != nil {
		return brokerstate.RootAssignment{}, false, err
	}
	if strings.TrimSpace(key) != req.RequestID {
		return brokerstate.RootAssignment{}, false, brokerstate.Refuse(http.StatusUnprocessableEntity, "idempotency_mismatch",
			"The Idempotency-Key header must equal request_id.")
	}
	receipt := requestreceipt.Key{Scope: ScopeRootAssignments, Actor: "machine", Key: req.RequestID}
	claim, err := b.tasks.Store.ClaimReceipt(ctx, receipt, AssignmentDigest(req), requestreceipt.Policy{}, b.tasks.Now())
	if err != nil {
		return brokerstate.RootAssignment{}, false, brokerstate.StoreError(err)
	}
	switch claim.Outcome {
	case requestreceipt.Replay:
		var answer struct {
			ID string `json:"id"`
		}
		if claim.Answer.Status != http.StatusOK || json.Unmarshal(claim.Answer.Body, &answer) != nil {
			var r brokerstate.StoredRefusal
			_ = json.Unmarshal(claim.Answer.Body, &r)
			return brokerstate.RootAssignment{}, false, brokerstate.Refusal{Status: claim.Answer.Status, Code: r.Code, Message: r.Message, RawMessage: true, Extra: r.Extra}
		}
		a, err := b.RootAssignmentByID(ctx, answer.ID)
		return a, true, err
	case requestreceipt.Mismatch:
		return brokerstate.RootAssignment{}, false, brokerstate.Refuse(http.StatusConflict, "request_conflict",
			"This request_id was already used for a different assignment; nothing was opened.")
	case requestreceipt.New:
	default:
		_, err, _ := b.runtime.Claimed(ctx, receipt, claim)
		return brokerstate.RootAssignment{}, false, err
	}
	answered := false
	defer func() {
		if !answered {
			_ = b.tasks.Store.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()
	if err := b.dispatch.admitDispatch(); err != nil {
		return brokerstate.RootAssignment{}, false, err
	}
	now := b.tasks.Now()
	id := b.dispatch.AllocateTaskID()
	dir := filepath.Join(b.AssignmentRoot(), id)
	resolvedModel := req.Model
	if resolvedModel == "" || resolvedModel == "default" {
		if def := b.host.DefaultModel(req.Assistant); def != "" {
			resolvedModel = def
		}
	}
	resolvedEffort := req.ReasoningEffort
	if resolvedEffort == "" && (req.Assistant == project.AssistantCodex || req.Assistant == project.AssistantAntigravity) {
		resolvedEffort = b.host.DefaultReasoningEffort(req.Assistant)
	}
	a := brokerstate.RootAssignment{
		ID: id, RequestID: req.RequestID, Assistant: req.Assistant, Model: resolvedModel, ReasoningEffort: resolvedEffort,
		ProjectDir: filepath.Clean(req.ProjectDir), Label: strings.TrimSpace(req.Label), State: brokerstate.AssignmentAccepted,
		Assignment: req.Assignment, CreatedAt: now.Unix(), Ownership: "independent_root",
		BriefPath: filepath.Join(dir, "ASSIGNMENT.md"), Persona: req.Persona, BriefLanguage: b.host.DisplayLanguage(),
		BotOwner: req.BotOwner,
	}
	if req.AssistantActor != nil {
		if err := b.runtime.RecheckAssistantTurn(ctx, *req.AssistantActor); err != nil {
			b.dispatch.refundDispatch()
			return brokerstate.RootAssignment{}, false, err
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "artifacts"), 0o700); err != nil {
		b.dispatch.refundDispatch()
		return brokerstate.RootAssignment{}, false, brokerstate.RefuseRaw(http.StatusServiceUnavailable, "persistence_failed", err.Error())
	}
	brief := AssignmentBrief(id, req.Assignment, req.Persona, personas.Path(b.tasks.Dir, req.Persona), a.BriefLanguage)
	if req.Handoff != nil {
		// The pack failing never fails the assignment; the brief says it failed.
		pack, err := b.writeHandoffPack(ctx, dir, *req.Handoff)
		if pack == "" {
			pack = filepath.Join(dir, "handoff")
		}
		brief = withHandoff(brief, HandoffSection(pack, err))
	}
	if req.BotOwner != nil {
		brief += brokerstate.RootBotSection(*req.BotOwner)
	}
	if err := brokerstate.WriteFileSync(a.BriefPath, []byte(brief)); err != nil {
		b.dispatch.refundDispatch()
		return brokerstate.RootAssignment{}, false, brokerstate.RefuseRaw(http.StatusServiceUnavailable, "persistence_failed", err.Error())
	}
	if req.AssistantActor != nil {
		if err := b.runtime.RecheckAssistantTurn(ctx, *req.AssistantActor); err != nil {
			b.dispatch.refundDispatch()
			return brokerstate.RootAssignment{}, false, err
		}
	}
	if err := b.AcceptRootAssignment(ctx, a, receipt, now); err != nil {
		b.dispatch.refundDispatch()
		return brokerstate.RootAssignment{}, false, brokerstate.StoreError(err)
	}
	answered = true
	b.runtime.RunEffectFault("root_assignment.accepted", ledger.Effect{Subject: id})
	if req.ReturnOnAcceptance {
		b.runtime.LaunchAcceptedRoot(ctx, a, req, dir)
		return a, false, nil
	}
	return b.FinishRootAssignment(ctx, a, req, dir), false, nil
}

func (b *Coordination) AcceptRootAssignment(ctx context.Context, a brokerstate.RootAssignment, receipt requestreceipt.Key, now time.Time) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	answer, _ := json.Marshal(map[string]string{"id": a.ID})
	payload, _ := json.Marshal(map[string]any{"id": a.ID, "state": a.State})
	return b.tasks.Store.CreateOpenedWithReceipt(ctx, ledger.TableRootAssignments,
		ledger.Opened{ID: a.ID, State: a.State, Record: body, CreatedAt: now, UpdatedAt: now},
		[]ledger.Event{{Kind: "root_assignment.accepted", Subject: a.ID, Payload: payload}},
		receipt, requestreceipt.Answer{Status: http.StatusOK, Body: answer})
}

// briefAssignment records the attempt, then types the line — the attempt is
// durable before the keystroke, so it is never made twice. On an error nothing
// is recorded but the attempt: the caller decides whether it failed, telling
// nothing-typed from maybe-typed.
func (b *Coordination) briefAssignment(ctx context.Context, a brokerstate.RootAssignment) (brokerstate.RootAssignment, error) {
	if a.Executor == nil {
		return a, errors.New("the Root Assignment names no terminal to brief")
	}
	if _, err := b.UpdateAssignment(ctx, a.ID, "root_assignment.briefing", func(x *brokerstate.RootAssignment) {
		x.BriefAttemptedAt = b.tasks.Now().Unix()
	}); err != nil {
		return a, err
	}
	if err := b.host.TypeLine(ctx, a.Executor.TerminalID, AssignmentLine(a.ID, a.BriefPath, a.BriefLanguage)); err != nil {
		return a, err
	}
	out, _ := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.briefed", func(x *brokerstate.RootAssignment) {
		x.State, x.BriefedAt = brokerstate.AssignmentBriefed, b.tasks.Now().Unix()
	})
	return out, nil
}

func (b *Coordination) failAssignment(ctx context.Context, id, failure string) brokerstate.RootAssignment {
	record, cancel := brokerstate.RecordContext(ctx)
	defer cancel()
	var out brokerstate.RootAssignment
	_, effectIDs, err := b.tasks.Store.UpdateOpenedWithEffects(record, ledger.TableRootAssignments, id, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
		var a brokerstate.RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, nil, err
		}
		wasFailed := a.State == brokerstate.AssignmentFailed
		a.State, a.Failure = brokerstate.AssignmentFailed, failure
		out = a
		body, _ := json.Marshal(a)
		payload, _ := json.Marshal(map[string]any{"root_assignment": id, "state": a.State})
		var effects []ledger.Effect
		if !wasFailed && a.BotOwner != nil && a.BotOwner.DeliveredAt == 0 && b.runtime.RootClosedSink() != nil {
			effects = append(effects, ledger.Effect{Kind: brokerstate.EffectAssistantRootClosed, Subject: id, Payload: payload})
		}
		return &ledger.Opened{ID: id, State: a.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.tasks.Now()},
			[]ledger.Event{{Kind: "root_assignment.failed", Subject: id, Payload: payload}}, effects, nil
	})
	if err == nil && len(effectIDs) > 0 {
		b.runtime.RunRecorded(ctx, effectIDs)
	}
	return out
}

// RootAssignments is the newest first.
func (b *Coordination) RootAssignments(ctx context.Context) ([]brokerstate.RootAssignment, error) {
	rows, err := b.tasks.Store.ListOpened(ctx, ledger.TableRootAssignments, brokerstate.AssignmentListLimit)
	if err != nil {
		return nil, brokerstate.StoreError(err)
	}
	out := make([]brokerstate.RootAssignment, 0, len(rows))
	for _, o := range rows {
		var a brokerstate.RootAssignment
		if json.Unmarshal(o.Record, &a) == nil {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// RootAssignmentByID reads one.
func (b *Coordination) RootAssignmentByID(ctx context.Context, id string) (brokerstate.RootAssignment, error) {
	o, err := b.tasks.Store.ReadOpened(ctx, ledger.TableRootAssignments, id)
	if errors.Is(err, ledger.ErrNoOpened) {
		return brokerstate.RootAssignment{}, brokerstate.Refuse(http.StatusNotFound, "not_found", "No Root Assignment named that.")
	}
	if err != nil {
		return brokerstate.RootAssignment{}, brokerstate.StoreError(err)
	}
	var a brokerstate.RootAssignment
	if err := json.Unmarshal(o.Record, &a); err != nil {
		return brokerstate.RootAssignment{}, brokerstate.RefuseWith(http.StatusConflict, "root_assignment_unreadable",
			"A Root Assignment with this id is stored and cannot be read.", map[string]any{"id": id})
	}
	return a, nil
}

func (b *Coordination) recordAssignmentOutcome(ctx context.Context, id, kind string, change func(*brokerstate.RootAssignment)) (brokerstate.RootAssignment, error) {
	record, cancel := brokerstate.RecordContext(ctx)
	defer cancel()
	return b.UpdateAssignment(record, id, kind, change)
}

func (b *Coordination) UpdateAssignment(ctx context.Context, id, kind string, change func(*brokerstate.RootAssignment)) (brokerstate.RootAssignment, error) {
	var out brokerstate.RootAssignment
	_, err := b.tasks.Store.UpdateOpened(ctx, ledger.TableRootAssignments, id, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var a brokerstate.RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, err
		}
		change(&a)
		out = a
		body, _ := json.Marshal(a)
		payload, _ := json.Marshal(map[string]any{"root_assignment": id, "state": a.State})
		return &ledger.Opened{ID: id, State: a.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.tasks.Now()},
			[]ledger.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return out, err
}

// packageRoots are the distinct parents of the add-dir folders that lie
// inside the broker's state directory, in order. Any other folder is left to
// Claude Code's own question.
func packageRoots(state string, addDirs []string) []string {
	if state == "" {
		return nil
	}
	base := filepath.Clean(state)
	var roots []string
	seen := map[string]bool{}
	for _, dir := range addDirs {
		parent := filepath.Dir(filepath.Clean(dir))
		rel, err := filepath.Rel(base, parent)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) || seen[parent] {
			continue
		}
		seen[parent] = true
		roots = append(roots, parent)
	}
	return roots
}
