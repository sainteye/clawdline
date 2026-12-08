package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// GateDispatch is the closed daemon-authored request for an independent
// checker. Callers cannot choose permissions, claims, isolation, or kind.
type GateDispatch struct {
	TaskID       string
	WorkID       string
	Title        string
	Instructions string
	Persona      string
	Root         model.RootRef
	Gate         brokerstate.GateOrigin
}

// DispatchGate persists the immutable task brief before asking Dispatch to
// create any terminal. A replay of the same deterministic task id returns the
// already-held task and never opens a second checker.
func (b *Coordination) DispatchGate(ctx context.Context, in GateDispatch) (Dispatched, error) {
	record := brokerstate.Record{
		Protocol:            brokerstate.Protocol,
		ID:                  in.TaskID,
		Kind:                brokerstate.TaskKindVerificationGate,
		Assistant:           "codex",
		PermissionMode:      "ask",
		Claims:              []string{},
		Isolation:           brokerstate.IsolationWorktree,
		ProjectDir:          in.Gate.Candidate.Repository,
		Title:               in.Title,
		Instructions:        in.Instructions,
		TimeoutMinutes:      30,
		Root:                &in.Root,
		WorkID:              in.WorkID,
		CreatedAt:           b.tasks.Now().UTC(),
		RecordLaunchOptions: brokerstate.RecordLaunchOptions{Persona: in.Persona},
		RecordOwnership:     brokerstate.RecordOwnership{Gate: &in.Gate},
	}
	brief := record.Brief()
	body, err := json.Marshal(brief)
	if err != nil {
		return Dispatched{}, err
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return Dispatched{}, err
	}
	if err := b.dispatch.WriteBriefOnce(in.TaskID, raw); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return Dispatched{}, err
		}
		existingBody, readErr := os.ReadFile(filepath.Join(b.tasks.Resources.Tasks.Path(in.TaskID), "task.json"))
		var existing task.Brief
		if readErr != nil || json.Unmarshal(existingBody, &existing) != nil {
			return Dispatched{}, model.Refuse(409, "gate_replay_mismatch", "The existing checker brief cannot prove the requested replay identity.")
		}
		var existingGate brokerstate.GateOrigin
		if json.Unmarshal(existing.VerificationGate, &existingGate) != nil || existing.TaskID != in.TaskID ||
			existing.Kind != brokerstate.TaskKindVerificationGate || existing.Assistant != "codex" || existing.Isolation != brokerstate.IsolationWorktree ||
			existing.ProjectDir != in.Gate.Candidate.Repository || existing.WorkID != in.WorkID || existing.Persona != in.Persona ||
			len(existing.Claims) != 0 || !reflect.DeepEqual(existingGate, in.Gate) {
			return Dispatched{}, model.RefuseRaw(409, "gate_replay_mismatch",
				fmt.Sprintf("Task %s already has a different immutable checker identity.", in.TaskID))
		}
	}
	return b.dispatch.Dispatch(ctx, DispatchRequest{TaskID: in.TaskID, Secret: brokerstate.NewSecret(), InternalGate: true})
}

// FindGateRespawn reconciles a Respawn response lost after the descendant was
// durably admitted. A gate family has at most one descendant, so more than one
// is corruption and is never guessed through.
func (b *Coordination) FindGateRespawn(ctx context.Context, parent string) (brokerstate.Record, bool, error) {
	records, _, err := b.tasks.Records(ctx)
	if err != nil {
		return brokerstate.Record{}, false, err
	}
	var found brokerstate.Record
	for _, record := range records {
		if record.RespawnOf != parent || record.Gate == nil || record.Kind != brokerstate.TaskKindVerificationGate {
			continue
		}
		if found.ID != "" && found.ID != record.ID {
			return brokerstate.Record{}, false, model.Refuse(409, "gate_respawn_ambiguous", "More than one checker descendant claims the same gate attempt.")
		}
		found = record
	}
	return found, found.ID != "", nil
}

func (b *Coordination) PurgeGateSubmissions(taskID string) error {
	return b.tasks.Resources.Tasks.PurgeGateSubmissions(taskID)
}
