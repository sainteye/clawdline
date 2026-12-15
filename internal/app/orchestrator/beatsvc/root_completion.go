package beatsvc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

var ErrRootDeliveryPending = errors.New("Root delivery is pending")

func rootDeliveryPending(state string) bool {
	return state == ledger.EffectPending || state == ledger.EffectStarted
}

// RecordRootClosure links an actual Session close to the assignment whose
// launch identity the close route verified before taking the terminal away.
// The store update and its event are one transaction; a repeat writes neither.
func (b *Service) RecordRootClosure(ctx context.Context, id string, closed session.Session, method string, forced bool) error {
	if method != "close" && method != "archive" && method != "scheduled" && method != "automatic" && !(method == "cancelled" && forced) {
		return errors.New("root closure has no verified close method")
	}
	return b.recordRootClosure(ctx, id, closed, method, forced, 0)
}

func (b *Service) recordRootClosure(ctx context.Context, id string, closed session.Session, method string, forced bool, openedAt int64) error {
	if b == nil || b.tasks.Store == nil || id == "" || closed.ID == "" {
		return errors.New("root closure has no verified assignment and close identity")
	}
	var effectIDs []int64
	persist := func() error {
		_, ids, err := b.tasks.Store.Handovers.UpdateRootWithEffectState(ctx, id, botsvc.EffectAssistantRootDelivered, func(o ledger.Opened, deliveryState string) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
			var a model.RootAssignment
			if err := json.Unmarshal(o.Record, &a); err != nil {
				return nil, nil, nil, err
			}
			if (a.State != model.AssignmentBriefed && method != "cancelled") || a.Executor == nil || a.Executor.TerminalID != closed.ID ||
				a.Executor.Backend != string(closed.Backend) || a.Assistant != string(closed.Assistant) {
				return nil, nil, nil, errors.New("closed Session is not the Root Assignment executor")
			}
			if method == "vanished" && (a.BotOwner == nil || a.Executor.OpenedAt != openedAt) {
				return nil, nil, nil, nil
			}
			kind := "root_assignment.closed"
			if a.Closure != nil {
				if a.Closure.Method != "vanished" || method == "vanished" {
					return nil, nil, nil, nil
				}
				kind = "root_assignment.close_confirmed"
			}
			if method == "vanished" && rootDeliveryPending(deliveryState) {
				return nil, nil, nil, ErrRootDeliveryPending
			}
			a.Closure = &model.RootAssignmentClosure{TerminalID: closed.ID, ConversationID: closed.ConversationID,
				Method: method, Forced: forced, Safe: method != "vanished" && !forced, ClosedAt: b.tasks.Now().Unix()}
			body, err := json.Marshal(a)
			if err != nil {
				return nil, nil, nil, err
			}
			payload, err := json.Marshal(a.Closure)
			if err != nil {
				return nil, nil, nil, err
			}
			var effects []ledger.Effect
			if kind == "root_assignment.closed" && a.BotOwner != nil && b.bots != nil {
				reported := a.BotOwner.DeliveredAt != 0 || method == "vanished" && deliveryState != ""
				if reported && b.bots.RootChangedSink() != nil {
					effects = append(effects, ledger.Effect{Kind: brokerstate.EffectAssistantRootReconciled, Subject: a.ID, Payload: payload})
				} else if !reported && b.bots.RootClosedSink() != nil {
					effects = append(effects, ledger.Effect{Kind: brokerstate.EffectAssistantRootClosed, Subject: a.ID, Payload: payload})
				}
			}
			return &ledger.Opened{ID: o.ID, State: o.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.tasks.Now()},
				[]ledger.Event{{Kind: kind, Subject: id, Payload: payload}}, effects, nil
		})
		effectIDs = ids
		return err
	}
	var err error
	if method == "vanished" && session.OwningSource(closed) == "owned" && b.host.Sessions != nil && b.host.Sessions.SupportsAbsentOwnedRoot() {
		err = b.host.Sessions.WithAbsentOwnedRoot(ctx, closed.Assistant, closed.ID, persist)
	} else {
		err = persist()
	}
	if err != nil {
		return err
	}
	if len(effectIDs) > 0 {
		b.runtime.RunRecorded(ctx, effectIDs)
	}
	return nil
}

// reconcileVanishedBotRoots uses the same inventory as the rest of the beat,
// including on the first pass after daemon startup.
func (b *Service) reconcileVanishedBotRoots(ctx context.Context, rd brokerstate.Reading) {
	if !rd.HasCurrentInventory() {
		return
	}
	after := ""
	for {
		records, next, err := b.tasks.Store.Handovers.PendingBotRootClosures(ctx, after, brokerstate.AssignmentListLimit)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("orchestrator: cannot read Bot Roots for absence reconciliation: %v", err)
			}
			return
		}
		for _, raw := range records {
			var a model.RootAssignment
			if json.Unmarshal(raw, &a) != nil {
				continue
			}
			if err := b.RecordVanishedBotRoot(ctx, rd, a); err != nil && !errors.Is(err, ErrRootDeliveryPending) && ctx.Err() == nil {
				log.Printf("orchestrator: cannot record vanished Bot Root %s: %v", a.ID, err)
			}
		}
		if len(records) < brokerstate.AssignmentListLimit {
			return
		}
		after = next
	}
}

func (b *Service) RecordVanishedBotRoot(ctx context.Context, rd brokerstate.Reading, a model.RootAssignment) error {
	if a.State != model.AssignmentBriefed || a.Executor == nil || a.Executor.TerminalID == "" ||
		a.BotOwner == nil || a.Closure != nil || !rd.HasCurrentInventory() {
		return nil
	}
	// A fresh caller can join an in-flight scan that started before this
	// Root opened. The assignment stores only whole seconds.
	if rd.Inventory.ObservedAt.Unix() <= max(a.BriefedAt, a.Executor.OpenedAt) {
		return nil
	}
	target := session.Session{ID: a.Executor.TerminalID, Backend: session.Backend(a.Executor.Backend), Assistant: session.Assistant(a.Assistant)}
	if _, present := rd.Session(target.ID); present {
		return nil
	}
	source := session.OwningSource(target)
	if proves, _ := rd.Inventory.ProvesAbsence(source); !proves {
		return nil
	}
	return b.recordRootClosure(ctx, a.ID, target, "vanished", false, a.Executor.OpenedAt)
}

// RootCleanup projects the current evidence without changing the assignment
// or treating the brief directory, project checkout or shared cache as scratch.
func (b *Service) RootCleanup(ctx context.Context, rd brokerstate.Reading, a model.RootAssignment) *model.RootCleanupEligibility {
	p := RootCleanupWithOccupancy(rd, a, func(paths ...string) (string, error) {
		return b.maintenance.Occupied(ctx, paths...)
	})
	b.projectRegisteredRootResources(ctx, a.ID, p)
	return p
}

func RootCleanupWithOccupancy(rd brokerstate.Reading, a model.RootAssignment, occupied func(...string) (string, error)) *model.RootCleanupEligibility {
	p := &model.RootCleanupEligibility{Owner: "unknown", Scratch: "unregistered", Preservation: "unverified",
		Reason: "completion_missing", NextOwner: "root"}
	p.Completion = a.Closure != nil && a.Executor != nil && a.Closure.Safe && !a.Closure.Forced &&
		a.Closure.TerminalID == a.Executor.TerminalID && a.Closure.ClosedAt > 0
	if a.Closure != nil && !p.Completion {
		p.Reason = "close_forced_or_uncertain"
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		p.Reason = "owner_unknown"
		p.NextOwner = "broker"
		return p
	}
	if _, present := rd.Session(a.Executor.TerminalID); present {
		p.Owner = "present"
		p.Reason = "owner_present"
		return p
	}
	if len(rd.Sessions) == 0 || !rd.SourceComplete(a.Executor.Backend) {
		p.Reason = "owner_unknown"
		p.NextOwner = "broker"
		return p
	}
	// A shell still working in the project or the brief directory is enough to
	// retain. These paths can be shared, so their emptiness is conservative
	// evidence only; it never by itself authorizes deletion.
	inside, err := occupied(a.ProjectDir, filepath.Dir(a.BriefPath))
	if err != nil {
		p.Reason = "owner_unknown"
		p.NextOwner = "broker"
		return p
	}
	if inside != "" {
		p.Owner = "present"
		p.Reason = "owner_present"
		return p
	}
	p.Owner = "absent"
	if p.Completion {
		p.Reason = "scratch_not_registered"
		p.NextOwner = "broker"
	}
	return p
}

// ProjectRootCleanup obtains a fresh terminal reading for the requested
// assignments. The stored rows never contain this transient conclusion.
func (b *Service) ProjectRootCleanup(ctx context.Context, assignments []model.RootAssignment) {
	rd := b.Read(ctx)
	occupied := b.maintenance.OccupancySnapshot(ctx)
	for i := range assignments {
		assignments[i].Cleanup = RootCleanupWithOccupancy(rd, assignments[i], occupied)
		b.projectRegisteredRootResources(ctx, assignments[i].ID, assignments[i].Cleanup)
	}
}

// A Root projection is not an aggregate deletion grant. Registered resource
// plans independently show retention, output manifests, pins and live readers.
func (b *Service) projectRegisteredRootResources(ctx context.Context, id string, p *model.RootCleanupEligibility) {
	if b.tasks.Resources.Managed == nil {
		return
	}
	rows, _, err := b.tasks.Store.Resources.TaskResourcesByOwnerPage(ctx, "root", id, "")
	if err != nil {
		p.Scratch = "unknown"
		p.Reason = "resource_register_unknown"
		return
	}
	if len(rows) == 0 {
		return
	}
	p.Scratch = "registered"
	p.Preservation = "per_resource_manifest"
	if p.Completion && p.Owner == "absent" {
		p.Reason = "inspect_registered_resources"
		p.NextOwner = "resource_service"
	}
}
