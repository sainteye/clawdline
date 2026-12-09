package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/project"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (b *Service) ownedChildAvailable(ctx context.Context) bool {
	return b.host.CanOpenOwnedChild() && b.host.OwnedChildren.Available(ctx)
}

func (b *Service) ownedChildAvailableFor(ctx context.Context, assistant string) bool {
	if assistant == project.AssistantAntigravity {
		return b.ownedChildAvailable(ctx)
	}
	return assistant == project.AssistantGrok && b.host.CanOpenOwnedChild() && b.host.OwnedChildren.ProviderAvailable(ctx, assistant)
}

func ownedChildMatches(s session.Session, id, native, cwd string) bool {
	return ownedChildMatchesFor(s, id, native, cwd, project.AssistantAntigravity)
}

func ownedChildMatchesFor(s session.Session, id, native, cwd, assistant string) bool {
	return id != "" && native != "" && filepath.IsAbs(cwd) &&
		strings.HasPrefix(id, "owned:acp:") && s.ID == id &&
		s.Backend == session.BackendOwned && s.Binding == session.BindingProtocol &&
		project.OwnedAssistant(assistant) && string(s.Assistant) == assistant && s.ConversationID == native &&
		filepath.Clean(s.CWD) == filepath.Clean(cwd)
}

func (b *Service) spawnOwnedChild(ctx context.Context, r brokerstate.Record, cwd string, opened func()) brokerstate.Record {
	fail := func(err error) brokerstate.Record {
		r.SpawnError = err.Error()
		if r.ChildTerminalID != "" {
			r.Unbriefed = true
		} else {
			r.State = model.StateSpawnFailed
		}
		return r
	}
	if !b.ownedChildAvailableFor(ctx, r.Assistant) {
		return fail(errors.New("provider_permission_unsupported"))
	}
	if r.Model != "" && !modelName(r.Model) {
		return fail(errors.New("invalid owned child model"))
	}
	if r.ReasoningEffort != "" && !project.KnownAntigravityEffort(r.ReasoningEffort) {
		return fail(errors.New("invalid owned child reasoning effort"))
	}
	parent := ""
	if r.Root != nil {
		parent = r.Root.SessionID
	}
	workflow, err := b.prepareWorkflowForAudience(ctx, cwd, parent, RecordAudience(r))
	if err != nil {
		return fail(err)
	}
	workflowBound := false
	defer func() {
		if !workflowBound {
			workflow.Fail(ctx)
		}
	}()
	prepared, err := b.prepareSquadLaunch(ctx, r.Persona, cwd, r.Claims)
	if err != nil {
		return fail(err)
	}
	if err := outboxsvc.Outside(); err != nil {
		return fail(err)
	}
	launchCtx, launchCancel := outboxsvc.EffectContext(ctx)
	defer launchCancel()
	owned, openErr := b.host.OwnedChildren.OpenChild(launchCtx, r, cwd, prepared.launch.ID, prepared.files, workflow)
	opened()
	if owned.Row.ID == "" {
		if prepared.launch.ID != "" {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		if openErr == nil {
			openErr = errors.New("owned_child_binding_invalid")
		}
		return fail(openErr)
	}
	// Retain even a failed configuration's identity. No input is possible until
	// both the task binding and the squad conversation are durable.
	r.ChildTerminalID, r.ChildConversationID = owned.Row.ID, owned.Row.ConversationID
	r.ChildBackend, r.SpawnedAt, r.State = "owned", b.tasks.Now(), model.StateSpawning
	r.Model, r.ReasoningEffort = owned.Model, owned.ReasoningEffort
	rec, cancel := outboxsvc.RecordContext(ctx)
	defer cancel()
	held, err := b.tasks.Mutate(rec, r.ID, "task.owned_send_intent", func(t *brokerstate.Record) error {
		t.ChildTerminalID, t.ChildConversationID, t.ChildBackend = r.ChildTerminalID, r.ChildConversationID, r.ChildBackend
		t.SpawnedAt, t.Model, t.ReasoningEffort = r.SpawnedAt, r.Model, r.ReasoningEffort
		if t.State == model.StateQueued {
			t.State = model.StateSpawning
		}
		return nil
	})
	if err != nil {
		if b.host.CanCloseOwnedChild() {
			if closeErr := b.host.OwnedChildren.CloseChild(rec, r.ChildTerminalID, r.ChildConversationID, cwd); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
		return fail(err)
	}
	if openErr != nil {
		if prepared.launch.ID != "" {
			_ = b.tasks.Store.Launches.FailSquadLaunch(rec, prepared.launch.ID)
		}
		return fail(openErr)
	}
	if !ownedChildMatchesFor(owned.Row, r.ChildTerminalID, r.ChildConversationID, cwd, r.Assistant) {
		return fail(errors.New("owned_child_binding_invalid"))
	}
	if prepared.launch.ID != "" {
		if err := b.recordSquadTerminal(rec, prepared, r.ChildTerminalID); err != nil {
			return fail(err)
		}
		if err := b.tasks.Store.Launches.BindSquadConversation(rec, prepared.launch.ID, r.ChildConversationID); err != nil {
			return fail(err)
		}
	}
	held, _, err = b.tasks.Record(rec, r.ID)
	if err != nil {
		return fail(err)
	}
	// A concurrent cancellation/result already owns the terminal state. Never
	// send a briefing to a task that ended while its Host was configuring.
	if held.State.Terminal() {
		// The task may have been cancelled before the open returned its row.
		// The Host callback still checks the original native binding itself.
		if b.host.CanCloseOwnedChild() {
			if err := b.host.OwnedChildren.CloseChild(rec, r.ChildTerminalID, r.ChildConversationID, cwd); err != nil {
				r.SpawnError = "owned_child_close_failed: " + err.Error()
			}
		}
		return r
	}
	if !b.host.CanType() {
		return fail(errors.New("owned_child_sender_unavailable"))
	}
	if err := workflow.Bind(rec, r.ChildTerminalID, r.ChildConversationID); err != nil {
		return fail(err)
	}
	workflowBound = true
	if err := b.host.TypeLine(launchCtx, r.ChildTerminalID, FirstLine(r, b.host.Language)); err != nil {
		r.SpawnError = err.Error()
		r.Unbriefed = brokerstate.NothingTyped(err)
	}
	// Uncertain writes are deliberately never replayed. A crash between open
	// and durable binding is not exactly-once; no second outbox is introduced.
	return r
}

func (b *Service) RunCloseOwnedChild(ctx context.Context, e ledger.Effect, c brokerstate.CloseChildEffect) outboxsvc.Result {
	fail := func(code string, err error) outboxsvc.Result {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: code, Err: err}
	}
	if !b.host.CanCloseOwnedChild() {
		return fail("owned_child_close_unavailable", nil)
	}
	if !strings.HasPrefix(c.Pane, "owned:acp:") || c.NativeID == "" || !filepath.IsAbs(c.CWD) {
		return fail("owned_child_binding_invalid", nil)
	}
	// The Host owns the exact native binding. A machine-wide terminal scan
	// cannot add evidence to it and must not block cancellation of this worker.
	if err := b.host.OwnedChildren.CloseChild(ctx, c.Pane, c.NativeID, c.CWD); err != nil {
		if b.tasks.Now().Sub(e.CreatedAt) >= pa.CompletionWakeRetryWindow {
			return fail("owned_child_close_failed", err)
		}
		return outboxsvc.Result{DeferErr: err}
	}
	payload, _ := json.Marshal(map[string]any{"task": e.Subject, "backend": "owned", "pane": c.Pane, "closed": true})
	return outboxsvc.Result{State: ledger.EffectDone, Outcome: "closed",
		Events: []ledger.Event{{Kind: "task.child.closed", Subject: e.Subject, Payload: payload}}}
}
