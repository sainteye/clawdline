package projectassistant

import (
	"context"
	"errors"
	"slices"
	"strconv"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type AgentRestRepository interface {
	AgentRest(context.Context, string, pa.Agent) (*pa.AgentRest, error)
}

func (ar *attemptRunner) checkAttemptBoundary(ctx context.Context, a *runtimeActor, bot pa.Bot, c pa.Conversation, t pa.Turn, checkMemory bool) error {
	if t.Room != nil {
		if err := ar.rooms.admitRoomTurn(ctx, *t.Room); err != nil {
			return err
		}
	}
	if t.Network != nil {
		if ar.o.NetworkCheck == nil {
			return runtimeFailure(pa.Unsupported, "network_gate")
		}
		if e := ar.o.NetworkCheck(ctx, t); e != nil {
			return e
		}
	}
	if pa.DiscoveryHandoffWork(t) != "" {
		if ar.o.DiscoveryCheck == nil {
			return runtimeFailure(pa.Unsupported, "discovery_handoff_gate")
		}
		if err := ar.o.DiscoveryCheck(ctx, t); err != nil {
			return err
		}
	}
	// Send holds the Store's memory guard here. Tool events can hold the
	// actor lock while committing through that same Store lock.
	if a.stopped.Load() || ctx.Err() != nil {
		return runtimeFailure(pa.ExecutionEffectUnknown, "stopped_before_attempt")
	}
	if err := ar.pool.authorized(ctx, a.key, bot.Project); err != nil {
		return err
	}
	_, current, err := currentForStart(ctx, ar.o.Repository, a.key, bot, c)
	if err != nil {
		return err
	}
	if current.BindingID != t.Fence.BindingID || current.Generation != t.Fence.Generation {
		return runtimeFailure(pa.StaleGeneration, "attempt_fence")
	}
	binding, err := ar.o.Repository.Binding(ctx, a.key, current.BindingID)
	if err != nil {
		return err
	}
	if binding.Revoked {
		return runtimeFailure(pa.Revoked, "attempt_binding")
	}
	resolved, err := ar.o.ProjectResolver.Resolve(ctx, pa.ProjectSelection{MachineID: bot.Key.MachineID, ProjectID: bot.Project.ProjectID})
	if err != nil {
		return err
	}
	if err = pa.ValidateTarget(pa.ProjectSelection{MachineID: bot.Key.MachineID, ProjectID: bot.Project.ProjectID}, resolved); err != nil {
		return err
	}
	if resolved.Scope != bot.Project {
		return runtimeFailure(pa.ScopeDenied, "attempt_project")
	}
	if !checkMemory {
		return nil
	}
	// WithCurrent owns the memory lock at Send; only Open reads it here.
	memory, err := ar.o.Memory.Current(ctx, a.key)
	if err != nil {
		return err
	}
	if memory.Revision != t.MemoryRevision {
		return runtimeFailure(pa.ContextStale, "attempt_memory")
	}
	return nil
}

// selectAgent retains the old internal query for callers that need only the Agent.
func (ar *attemptRunner) selectAgent(ctx context.Context, bot pa.Bot, t pa.Turn) (pa.Agent, error) {
	step, err := ar.selectStep(ctx, bot, t)
	return step.Agent, err
}

type selectedFallbackStep struct {
	pa.FallbackStep
	primaryRestReason string
}

func (ar *attemptRunner) selectStep(ctx context.Context, bot pa.Bot, t pa.Turn) (selectedFallbackStep, error) {
	primary := pa.FallbackStep{Agent: bot.Agent, LoginProfile: bot.LoginProfile}
	usePrimary := selectedFallbackStep{FallbackStep: primary}
	if t.RoutineRunID != "" || len(t.Attempts) == 0 && !pa.HasFallbacks(bot) {
		return usePrimary, nil
	}
	rests, ok := ar.o.Repository.(AgentRestRepository)
	if !ok && pa.HasFallbacks(bot) {
		return selectedFallbackStep{}, runtimeFailure(pa.Unsupported, "agent_rests")
	}
	var primaryRestReason string
	for _, step := range pa.StepChain(bot) {
		tried := false
		for _, f := range t.Attempts {
			if f.Agent == step.Agent && f.LoginProfile == step.LoginProfile {
				tried = true
				break
			}
		}
		if tried {
			continue
		}
		if ok {
			rest, err := loginRest(ctx, rests, bot.Key.MachineID, step.Agent, step.LoginProfile)
			if err != nil {
				return selectedFallbackStep{}, err
			}
			if rest != nil && ar.o.Clock().Before(rest.Until) {
				if step == primary && knownFallbackReason(ProviderFailureReason(rest.Reason)) {
					primaryRestReason = rest.Reason
				}
				continue
			}
		}
		if step.Agent != bot.Agent && bot.Mode != "" && bot.Mode != pa.AutoMode {
			if len(t.Attempts) == 0 {
				return usePrimary, nil
			}
			return selectedFallbackStep{}, runtimeFailure(pa.Unsupported, "fallback_mode")
		}
		return selectedFallbackStep{FallbackStep: step, primaryRestReason: primaryRestReason}, nil
	}
	if len(t.Attempts) == 0 {
		return usePrimary, nil
	}
	return selectedFallbackStep{}, runtimeFailure(pa.Unsupported, "agents_resting_or_attempted")
}

func (ar *attemptRunner) appendAttempt(ctx context.Context, a *runtimeActor, t *pa.Turn, stage pa.AttemptStage, binding *pa.ExecutionBinding, rest *pa.AgentRest) error {
	if len(t.Attempts) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for {
		// Native events may have appended facts while Open/Send/Wait ran. Reload
		// rather than overwriting that evidence with the worker's older snapshot.
		latest, err := ar.o.Repository.Turn(ctx, a.key, t.ID)
		if err != nil {
			return err
		}
		if latest.Fence != t.Fence || len(latest.Attempts) == 0 {
			return runtimeFailure(pa.StaleGeneration, "attempt_fence")
		}
		f := latest.Attempts[len(latest.Attempts)-1]
		f.Stage = stage
		switch stage {
		case pa.AttemptOpened:
			f.Opened = true
		case pa.AttemptSending:
			f.SendStarted = true
			f.Effect = "unknown"
		case pa.AttemptSent:
			f.SendReturned = true
		case pa.AttemptAnswered:
			f.AnswerObserved = true
		case pa.AttemptClosed:
			f.CleanupConfirmed = true
		}
		next := latest
		next.Attempts = append(slices.Clone(latest.Attempts), f)
		bot, err := ar.o.Repository.Bot(ctx, a.key)
		if err != nil {
			return err
		}
		cmd := runtimeCommand(a.key, pa.SendOperation, "runtime-attempt-"+next.ID+"-"+strconv.Itoa(len(next.Attempts)), f)
		_, err = mutateBot(ctx, *ar.o, bot, Mutation{Command: cmd, Turn: &next, Binding: binding, AgentRest: rest, Receipt: pa.Receipt{State: pa.EffectExecuting, ResourceID: next.ID}, Events: []pa.Event{{Fence: next.Fence, Kind: pa.TurnUpdated, Turn: &next}}})
		if err == nil {
			*t = next
			return nil
		}
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return err
		}
	}
}

// Only this explicit provider guarantee can enter the no-send transition. It
// is checked before Send is called, never in a Send/Wait/permission error path.
func (ar *attemptRunner) refuseBeforeSend(ctx context.Context, a *runtimeActor, t *pa.Turn, binding pa.ExecutionBinding, err error) (bool, error) {
	if len(t.Attempts) == 0 {
		return false, nil
	}
	var refusal *PreSendRefusal
	if !errors.As(err, &refusal) || refusal.Failure == nil || !knownFallbackReason(refusal.Failure.Reason) || t.RoutineRunID != "" {
		return false, nil
	}
	if pa.Code(err) == pa.ExecutionEffectUnknown || pa.Code(err) == pa.OutcomeUnknown {
		return false, nil
	}
	x, e := ar.o.Repository.Export(ctx, a.key)
	if e != nil {
		return false, e
	}
	// Contradictory durable effects override the explicit contract. Absence alone
	// is never the proof: PreSendRefusal is mandatory above.
	for _, p := range x.Permissions {
		if p.TurnID == t.ID {
			return false, nil
		}
	}
	for _, w := range x.WorkLinks {
		if w.TurnID == t.ID {
			return false, nil
		}
	}
	for _, m := range x.Messages {
		if m.TurnID == t.ID && m.ID != t.MessageID {
			return false, nil
		}
	}
	for _, event := range x.Events {
		if event.Fence == t.Fence && event.Trace != nil {
			return false, nil
		}
	}
	f := t.Attempts[len(t.Attempts)-1]
	if f.Stage != pa.AttemptOpening || f.SendStarted || f.NativeActivity || f.ToolActivity || f.SendReturned || f.AnswerObserved {
		return false, nil
	}
	f.Reason = string(refusal.Failure.Reason)
	f.Effect = "none"
	// Persist the refusal and revoke the old execution before Close. A crash
	// here remains unknown; recovery never advances the ledger automatically.
	f.Stage = pa.AttemptRefused
	t.Attempts = append(slices.Clone(t.Attempts), f)
	binding.Revoked = true
	latest, e := ar.o.Repository.Bot(ctx, a.key)
	if e != nil {
		return false, e
	}
	cmd := runtimeCommand(a.key, pa.SendOperation, "runtime-refused-"+t.ID+"-"+strconv.Itoa(f.Ordinal), f)
	_, e = mutateBot(ctx, *ar.o, latest, Mutation{Command: cmd, Turn: t, Binding: &binding, Receipt: pa.Receipt{State: pa.EffectExecuting, ResourceID: t.ID}, Events: []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: t}}})
	return e == nil, e
}

func terminalQuota(t pa.Turn, err error) *TerminalQuotaFailure {
	var quota *TerminalQuotaFailure
	if !mainChatTurn(t) || t.Room != nil || len(t.Attempts) == 0 ||
		!errors.As(err, &quota) || quota.Failure == nil || !pa.IsQuotaReason(string(quota.Failure.Reason)) {
		return nil
	}
	return quota
}

// closeQuotaAttempt runs after confirmed native cleanup. It re-reads the
// ledger because output, permissions and tool calls can arrive during Wait
// or cleanup. The transition, revocation and login rest are one transaction.
func (ar *attemptRunner) closeQuotaAttempt(ctx context.Context, a *runtimeActor, t *pa.Turn, binding pa.ExecutionBinding, reason ProviderFailureReason) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped.Load() || ctx.Err() != nil {
		return false, ctx.Err()
	}
	latest, err := ar.o.Repository.Turn(ctx, a.key, t.ID)
	if err != nil {
		return false, err
	}
	if latest.Fence != t.Fence || latest.State != pa.TurnRunning ||
		len(latest.Attempts) == 0 || a.steeredTurnID == t.ID {
		return false, nil
	}
	f := latest.Attempts[len(latest.Attempts)-1]
	if f.Stage != pa.AttemptSent || f.NativeActivity || f.ToolActivity || f.AnswerObserved || f.CleanupConfirmed {
		return false, nil
	}
	bot, err := ar.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return false, err
	}
	if err = ar.pool.authorized(ctx, a.key, bot.Project); err != nil {
		return false, err
	}
	f.Stage, f.Reason, f.Effect, f.CleanupConfirmed = pa.AttemptClosed, string(reason), "none", true
	latest.Attempts = append(slices.Clone(latest.Attempts), f)
	rest, err := ar.attemptRest(ctx, bot, latest)
	if err != nil {
		return false, err
	}
	binding.Revoked = true
	cmd := runtimeCommand(a.key, pa.SendOperation, "runtime-quota-"+t.ID+"-"+binding.Fence.BindingID, f)
	_, err = mutateBot(ctx, *ar.o, bot, Mutation{Command: cmd, Turn: &latest, Binding: &binding, AgentRest: rest,
		Receipt: pa.Receipt{State: pa.EffectExecuting, ResourceID: latest.ID}, Events: []pa.Event{{Fence: latest.Fence, Kind: pa.TurnUpdated, Turn: &latest}}})
	if err != nil {
		return false, err
	}
	*t = latest
	return true, nil
}

func (ar *attemptRunner) attemptRest(ctx context.Context, bot pa.Bot, t pa.Turn) (*pa.AgentRest, error) {
	store, ok := ar.o.Repository.(AgentRestRepository)
	if !ok {
		return nil, runtimeFailure(pa.Unsupported, "agent_rests")
	}
	f := t.Attempts[len(t.Attempts)-1]
	before, err := loginRest(ctx, store, bot.Key.MachineID, f.Agent, f.LoginProfile)
	if err != nil {
		return nil, err
	}
	rest := pa.RestAfter(bot.Key.MachineID, f.Agent, f.Reason, ar.o.Clock(), before)
	if rest != nil {
		rest.LoginProfile = f.LoginProfile
	}
	return rest, nil
}

// holdAttempt records cleanup knowledge without granting replay authority. It
// never promotes a diagnostic provider category to no-effect evidence.
func (ar *attemptRunner) holdAttempt(a *runtimeActor, turn pa.Turn, cause error, cleanup bool) error {
	if len(turn.Attempts) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), ar.o.Limits.CleanupTimeout)
	defer cancel()
	for {
		latest, err := ar.o.Repository.Turn(ctx, a.key, turn.ID)
		if err != nil {
			return err
		}
		if latest.Fence != turn.Fence || len(latest.Attempts) == 0 {
			return nil
		}
		f := latest.Attempts[len(latest.Attempts)-1]
		if f.Stage == pa.AttemptClosed || f.Stage == pa.AttemptHeld {
			return nil
		}
		f.Stage = pa.AttemptHeld
		f.Effect = "unknown"
		f.CleanupConfirmed = cleanup
		var failure *ProviderFailure
		if errors.As(cause, &failure) {
			f.Reason = string(failure.Reason)
		}
		latest.Attempts = append(slices.Clone(latest.Attempts), f)
		bot, err := ar.o.Repository.Bot(ctx, a.key)
		if err != nil {
			return err
		}
		var rest *pa.AgentRest
		if cleanup && terminalQuota(latest, cause) != nil {
			rest, err = ar.attemptRest(ctx, bot, latest)
			if err != nil {
				return err
			}
		}
		cmd := runtimeCommand(a.key, pa.SendOperation, "runtime-held-"+turn.ID+"-"+f.Fence.BindingID, f)
		_, err = mutateBot(ctx, *ar.o, bot, Mutation{Command: cmd, Turn: &latest, AgentRest: rest, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: turn.ID}, Events: []pa.Event{{Fence: latest.Fence, Kind: pa.TurnUpdated, Turn: &latest}}})
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return err
		}
	}
}

func knownFallbackReason(reason ProviderFailureReason) bool {
	switch reason {
	case ProviderUsageExhausted, ProviderOutOfCredits, ProviderRateLimited, ProviderOverloaded, ProviderSignedOut, ProviderModelMissing:
		return true
	}
	return false
}

func attemptSwitchNotice(x Export, t pa.Turn, primary pa.Agent, profiles ...string) string {
	if len(t.Attempts) == 0 {
		return ""
	}
	first := t.Attempts[0]
	effective := t.Attempts[len(t.Attempts)-1]
	before := pa.FallbackStep{Agent: primary}
	if len(profiles) > 0 {
		before.LoginProfile = profiles[0]
	}
	var generation int64
	for _, b := range x.Bindings {
		if b.SessionSlot == "" && b.Fence.Generation < first.Fence.Generation && b.Fence.Generation > generation {
			before = pa.FallbackStep{Agent: b.Agent, LoginProfile: b.LoginProfile}
			generation = b.Fence.Generation
		}
	}
	if before.Agent == effective.Agent && before.LoginProfile == effective.LoginProfile {
		return ""
	}
	return "Agent login switched / 已切換 Agent 登入身分：" + pa.LoginKey(before.Agent, before.LoginProfile) + " → " + pa.LoginKey(effective.Agent, effective.LoginProfile)
}

func loginRest(ctx context.Context, store AgentRestRepository, machine string, agent pa.Agent, profile string) (*pa.AgentRest, error) {
	if profile == "" {
		return store.AgentRest(ctx, machine, agent)
	}
	if p, ok := store.(interface {
		ProfileRest(context.Context, string, pa.Agent, string) (*pa.AgentRest, error)
	}); ok {
		return p.ProfileRest(ctx, machine, agent, profile)
	}
	return nil, runtimeFailure(pa.Unsupported, "profile_rests")
}
