package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The recipient's worker lock fences the caller. The owner's aggregate and
// routine versions serialize writes with its main chat and scheduler.
func (r *Engine) delegatedRoutine(ctx context.Context, f pa.Fence, turn pa.Turn, q RoutineRequest, current Export) (RoutineResult, error) {
	p, err := r.collaboration()
	if err != nil {
		return RoutineResult{}, err
	}
	x, err := p.Exchange(ctx, f.Key, turn.ExchangeID)
	if err != nil {
		return RoutineResult{}, err
	}
	canPause := x.AllowsRoutinePause(f, turn.ID)
	if q.Action == "list" && !canPause && x.Target.Key == f.Key {
		return listRoutines(current), nil
	}
	canSave := q.Action == "save" && x.AllowsRoutineCreation(f, turn.ID)
	if !canSave && !(canPause && (q.Action == "list" || q.Action == "enable" && q.Enabled != nil && !*q.Enabled)) {
		return RoutineResult{}, runtimeFailure(pa.ScopeDenied, "routine_delegation")
	}
	owner, err := r.o.Repository.Bot(ctx, x.Target.Key)
	if err != nil {
		return RoutineResult{}, err
	}
	if owner.Project != x.DestinationProject() || owner.ConversationID != x.Target.ConversationID {
		return RoutineResult{}, runtimeFailure(pa.ScopeDenied, "routine_owner")
	}
	if err = r.authorized(ctx, owner.Key, owner.Project); err != nil {
		return RoutineResult{}, err
	}
	switch q.Action {
	case "save":
		return r.saveDelegatedRoutine(ctx, owner, x, q)
	case "list":
		return r.listDelegatedRoutines(ctx, owner, current)
	default:
		return r.pauseDelegatedRoutine(ctx, owner, x, q)
	}
}

func (r *Engine) listDelegatedRoutines(ctx context.Context, owner pa.Bot, current Export) (RoutineResult, error) {
	if current.Bot.Key != owner.Key {
		var err error
		current, err = r.o.Repository.Export(ctx, owner.Key)
		if err != nil {
			return RoutineResult{}, err
		}
	}
	out := RoutineResult{Definitions: []pa.Routine{}}
	for _, d := range current.Routines {
		if d.Key == owner.Key && d.Project == owner.Project && d.ConversationID == owner.ConversationID &&
			!d.Deleted && !d.FollowUp {
			out.Definitions = append(out.Definitions, d)
		}
	}
	return out, r.authorized(ctx, owner.Key, owner.Project)
}

func (r *Engine) pauseDelegatedRoutine(ctx context.Context, owner pa.Bot, x pa.Exchange, q RoutineRequest) (RoutineResult, error) {
	if q.ID == "" || q.IdempotencyKey == "" || len(q.IdempotencyKey) > pa.MaxNameRunes {
		return RoutineResult{}, runtimeFailure(pa.Invalid, "routine_command")
	}
	cmd := r.command(owner.Key, pa.EditOperation, "routine-delegated-pause-"+x.ID+"-"+q.IdempotencyKey, q)
	if prior, err := r.replay(ctx, cmd, pa.EditOperation); err != nil {
		return RoutineResult{}, err
	} else if prior != nil {
		return routineWriteResult(q, prior.ResourceID), nil
	}
	repo, ok := r.o.Repository.(HumanRoutineRepository)
	if !ok {
		return RoutineResult{}, runtimeFailure(pa.Unsupported, "routine_definition")
	}
	d, err := repo.RoutineDefinition(ctx, owner.Key, q.ID)
	if err != nil {
		return RoutineResult{}, err
	}
	f := pa.Fence{Key: owner.Key, Project: owner.Project, ConversationID: owner.ConversationID}
	if d.Key != f.Key || d.Project != f.Project || d.ConversationID != f.ConversationID || d.FollowUp {
		return RoutineResult{}, runtimeFailure(pa.ScopeDenied, "routine_owner")
	}
	m, err := prepareRoutineMutation(f, q, cmd, []pa.Routine{d}, nil, r.o.Clock(), r.o.ID, r.newRoutineRun)
	if err != nil {
		return RoutineResult{}, err
	}
	if err = r.authorized(ctx, owner.Key, owner.Project); err != nil {
		return RoutineResult{}, err
	}
	rec, err := r.mutate(ctx, owner, m)
	return routineWriteResult(q, rec.ResourceID), err
}

func (r *Engine) saveDelegatedRoutine(ctx context.Context, owner pa.Bot, x pa.Exchange, q RoutineRequest) (RoutineResult, error) {
	if q.ID != "" {
		return RoutineResult{}, runtimeFailure(pa.ScopeDenied, "routine_delegation_create")
	}
	for _, trigger := range q.Triggers {
		switch trigger.Type {
		case "interval", "once", "cron":
		default:
			return RoutineResult{}, runtimeFailure(pa.ScopeDenied, "routine_delegation_trigger")
		}
	}
	if q.IdempotencyKey == "" || len(q.IdempotencyKey) > pa.MaxNameRunes {
		return RoutineResult{}, runtimeFailure(pa.Invalid, "routine_command")
	}
	cmd := r.command(owner.Key, pa.EditOperation, "routine-delegated-"+x.ID, q)
	if prior, err := r.replay(ctx, cmd, pa.EditOperation); err != nil {
		return RoutineResult{}, err
	} else if prior != nil {
		return routineWriteResult(q, prior.ResourceID), nil
	}
	ownerFence := pa.Fence{Key: owner.Key, Project: owner.Project, ConversationID: owner.ConversationID}
	if err := r.CheckHumanRoutine(ctx, owner, ownerFence); err != nil {
		return RoutineResult{}, err
	}
	m, err := prepareRoutineMutation(ownerFence, q, cmd, nil, nil, r.o.Clock(), r.o.ID, r.newRoutineRun)
	if err != nil {
		return RoutineResult{}, err
	}
	if err = r.authorized(ctx, owner.Key, owner.Project); err != nil {
		return RoutineResult{}, err
	}
	rec, err := r.mutate(ctx, owner, m)
	return routineWriteResult(q, rec.ResourceID), err
}
