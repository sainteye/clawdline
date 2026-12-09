package dispatchsvc

import (
	"context"
	"log"
	"net/http"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// CheckSquadDispatchActor ties an automatic assignment to the bound root
// terminal and provider conversation before opening a child. The target Project
// may differ from the actor's launch snapshot.
func (b *Service) CheckSquadDispatchActor(ctx context.Context, req DispatchRequest, record brokerstate.Record, rootTerminal string) error {
	if !b.SquadActorRequired || record.Root == nil || req.Respawn != nil || req.Schedule != nil || req.InternalGate {
		return nil
	}
	if record.Persona != "" {
		if b.Squad == nil || !b.Squad.SupportsAutoDispatch() {
			return model.Refuse(http.StatusServiceUnavailable, "squad_policy_unavailable", "Machine role dispatch setting is unavailable.")
		}
		enabled, err := b.Squad.AutoDispatchEnabled(ctx)
		if err != nil {
			return err
		}
		if !enabled {
			return model.Refuse(http.StatusConflict, "squad_auto_dispatch_disabled", "Automatic role selection is off on this machine.")
		}
	}
	actor, bound, err := b.tasks.Store.Launches.AuthenticateSquadActor(ctx, req.ActorCapability)
	if err != nil {
		return err
	}
	if !bound && req.ActorCapability == "" {
		// A Session opened before squad snapshots, or without a role, has no
		// capability. Preserve its existing dispatch route. A pending squad
		// launch cannot use this compatibility path.
		hasLaunch, err := b.tasks.Store.Launches.SquadHasLaunchForSession(ctx, rootTerminal, record.Root.SessionID)
		if err != nil {
			return err
		}
		if !hasLaunch {
			return nil
		}
	}
	if !bound || actor.TerminalID != rootTerminal || actor.ConversationID != record.Root.SessionID {
		return model.Refuse(http.StatusForbidden, "session_actor_required", "This dispatch needs the current root Session's squad capability.")
	}
	if record.Persona != "" && (actor.DefinitionID == "clawdline.persona.product-manager" || actor.DefinitionID == "clawdline.persona.architect") {
		if b.Squad == nil || !b.Squad.SupportsAutoAssignable() {
			return model.Refuse(http.StatusServiceUnavailable, "squad_policy_unavailable", "Role assignment settings are unavailable.")
		}
		allowed, err := b.Squad.AutoAssignable(ctx, record.Persona, record.ProjectDir)
		if err != nil {
			return err
		}
		if !allowed {
			return model.Refuse(http.StatusConflict, "persona_disabled_for_auto_assignment", "This role is disabled for automatic assignment in the target Project.")
		}
	}
	return nil
}

type brokerSquadLaunch struct {
	launch ledger.SquadLaunch
	files  squad.LaunchFiles
}

// prepareSquadLaunch publishes a persona's launch files. claims are the
// task's declared writes, nil when there is no task (a handoff), and decide
// which role skills the prompt lists (squad.PublishFor).
func (b *Service) prepareSquadLaunch(ctx context.Context, personaID, projectPath string, claims []string) (brokerSquadLaunch, error) {
	if personaID == "" || b.Squad == nil || !b.Squad.SupportsResolveSnapshot() || b.tasks.Store == nil {
		return brokerSquadLaunch{}, nil
	}
	document, err := b.Squad.ResolveSnapshot(ctx, personaID, projectPath)
	if err != nil {
		return brokerSquadLaunch{}, err
	}
	launch, err := b.tasks.Store.Launches.PrepareSquadLaunch(ctx, document)
	if err != nil {
		return brokerSquadLaunch{}, err
	}
	files, err := b.Squad.PublishFor(b.tasks.Dir, launch.ID, launch.SnapshotID, launch.ActorCapability, document,
		squad.LaunchTask{Claims: claims})
	if err != nil {
		_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, launch.ID)
		return brokerSquadLaunch{}, err
	}
	return brokerSquadLaunch{launch: launch, files: files}, nil
}

func (b *Service) recordSquadTerminal(ctx context.Context, prepared brokerSquadLaunch, terminalID string) error {
	if prepared.launch.ID == "" {
		return nil
	}
	// The provider already opened. Both records are retried by the inventory
	// observer; an error here must not turn a running child into an unowned
	// second launch on retry.
	if err := b.Squad.RecordTerminal(prepared.files, terminalID); err != nil {
		log.Printf("squad launch %s: terminal receipt could not be written: %v", prepared.launch.ID, err)
	}
	if err := b.tasks.Store.Launches.RecordSquadTerminal(ctx, prepared.launch.ID, terminalID); err != nil {
		log.Printf("squad launch %s: terminal binding pending recovery: %v", prepared.launch.ID, err)
		return err
	}
	return nil
}
