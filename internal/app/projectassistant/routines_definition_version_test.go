package projectassistant

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type routineVersionRepo struct {
	serviceRepo
	HumanRoutineRepository
	routines map[string]pa.Routine
	hooks    map[string]string
}

func (r *routineVersionRepo) RoutineDefinition(_ context.Context, _ pa.BotKey, id string) (pa.Routine, error) {
	d, ok := r.routines[id]
	if !ok {
		return pa.Routine{}, runtimeFailure(pa.NotFound, "routine")
	}
	return d, nil
}

func (r *routineVersionRepo) RoutineHook(_ context.Context, id string) (pa.Routine, string, error) {
	d, ok := r.routines[id]
	if !ok {
		return pa.Routine{}, "", runtimeFailure(pa.NotFound, "routine")
	}
	return d, r.hooks[id], nil
}

func (r *routineVersionRepo) QueuedRoutineRuns(context.Context, pa.BotKey, string) ([]pa.RoutineRun, error) {
	return nil, nil
}

func (r *routineVersionRepo) Commit(ctx context.Context, m Mutation) (pa.Receipt, error) {
	if m.Routine != nil {
		if prev, ok := r.routines[m.Routine.ID]; ok && m.Routine.Version != prev.Version+1 {
			return pa.Receipt{}, serviceFailure(pa.StaleVersion, "routine")
		}
		r.routines[m.Routine.ID] = *m.Routine
	}
	return r.serviceRepo.Commit(ctx, m)
}

type allowRoutineCapabilities struct {
	Runtime
}

func (allowRoutineCapabilities) CheckHumanRoutine(context.Context, pa.Bot, pa.Fence) error {
	return nil
}

func TestHumanRoutineEditSurvivesScheduledFiresButRejectsConcurrentDefinitionEdit(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	key := pa.BotKey{MachineID: "m1", BotID: "b1"}
	project := pa.ProjectScope{MachineID: "m1", ProjectID: "p1", CanonicalID: "c1", Kind: pa.RepositoryProject}
	conv := pa.Conversation{ID: "conv-1", Key: key, Generation: 1, BindingID: "bind-1"}
	bot := pa.Bot{
		Key:            key,
		Project:        project,
		ConversationID: conv.ID,
		Version:        1,
	}
	fence := currentFence(bot, conv)

	repo := &routineVersionRepo{
		serviceRepo: serviceRepo{
			bot:          bot,
			conversation: conv,
			receipts:     map[string]pa.Receipt{},
		},
		routines: map[string]pa.Routine{},
		hooks:    map[string]string{"r-1": "secret-1"},
	}

	// Existing routine at version 1, then fired twice in the background (version 3, definition_version 1).
	initial := pa.Routine{
		ID:             "r-1",
		Key:            key,
		Project:        project,
		ConversationID: conv.ID,
		Name:           "Hourly status",
		Instruction:    "Report health",
		TimeoutSeconds: 120,
		Enabled:        true,
	}
	var err error
	initial, err = pa.SetRoutineSchedule(initial, pa.Routine{}, []pa.RoutineTrigger{{Type: "interval", Seconds: 3600}}, now)
	if err != nil {
		t.Fatalf("SetRoutineSchedule: %v", err)
	}
	initial.AdvanceDefinitionVersion()
	initial.AdvanceRuntimeVersion()
	initial.AdvanceRuntimeVersion()
	repo.routines[initial.ID] = initial

	projects := &serviceProjects{
		resolution: pa.ProjectResolution{
			Scope:     project,
			Directory: "/fixture/project",
			Current:   true,
			Available: true,
		},
	}
	auth := Authority{
		PrincipalID:           "principal-1",
		ReaderID:              "principal-1",
		AuthorizationRevision: "grant-1",
		Feature:               pa.FeatureState{Enabled: true},
		Source:                pa.SourceStatus{MachineID: key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
	}

	var seq int
	svc, err := NewService(ServiceOptions{
		Repository: repo,
		Memory:     &serviceMemory{},
		Events:     &serviceEvents{},
		Runtime:    allowRoutineCapabilities{},
		Projects:   projects,
		Clock:      func() time.Time { return now },
		ID: func() string {
			seq++
			return fmt.Sprintf("id-%d", seq)
		},
		Authorize: func(context.Context, pa.BotKey, bool) (Authority, error) {
			return auth, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	cmd := func(idem string, req RoutineRequest, expected int64) HumanRoutineCommand {
		return HumanRoutineCommand{
			Command: pa.Command{
				Key:            key,
				Operation:      pa.EditOperation,
				IdempotencyKey: idem,
			},
			Fence:            fence,
			ExpectedRevision: expected,
			Request:          req,
		}
	}

	// 1. Editing with the revision captured before the scheduled fires (1) succeeds.
	_, err = svc.HumanRoutine(context.Background(), cmd("save-after-ticks", RoutineRequest{
		Action:         "save",
		ID:             "r-1",
		Name:           "Hourly status (updated)",
		Instruction:    "Report detailed health",
		TimeoutSeconds: 180,
		Triggers:       []pa.RoutineTrigger{{Type: "interval", Seconds: 3600}},
	}, 1))
	if err != nil {
		t.Fatalf("save with pre-tick revision 1 failed: %v", err)
	}
	updated := repo.routines["r-1"]
	if updated.Version != 4 || updated.DefinitionVersion != 4 {
		t.Fatalf("after save = (v=%d, def=%d), want (4, 4)", updated.Version, updated.DefinitionVersion)
	}

	// 2. A concurrent tab still holding revision 1 or 3 (or a future revision 99) must fail with pa_stale_version.
	for _, stale := range []int64{1, 3, 99} {
		_, err = svc.HumanRoutine(context.Background(), cmd(fmt.Sprintf("stale-%d", stale), RoutineRequest{
			Action:         "save",
			ID:             "r-1",
			Name:           "Conflicting edit",
			Instruction:    "Overwrite",
			TimeoutSeconds: 120,
			Triggers:       []pa.RoutineTrigger{{Type: "interval", Seconds: 3600}},
		}, stale))
		var fail *pa.Failure
		if !errors.As(err, &fail) || fail.Code != pa.StaleVersion || fail.Field != "routine_revision" {
			t.Fatalf("save with stale revision %d: err = %v, want pa_stale_version:routine_revision", stale, err)
		}
	}

	// 3. Another scheduled fire moves Version to 5 (DefinitionVersion remains 4).
	// Reading hook with revision 4 still succeeds, while save_progress requires exact Version 5.
	cur := repo.routines["r-1"]
	cur.AdvanceRuntimeVersion()
	repo.routines["r-1"] = cur

	if _, err := svc.HumanRoutineHook(context.Background(), cmd("hook-read", RoutineRequest{
		Action: "read_hook",
		ID:     "r-1",
	}, 4), false); err != nil {
		t.Fatalf("HumanRoutineHook with pre-tick revision 4 failed: %v", err)
	}

	_, err = svc.HumanRoutine(context.Background(), cmd("stale-progress", RoutineRequest{
		Action:  "save_progress",
		ID:      "r-1",
		Content: "some progress",
	}, 4))
	var fail *pa.Failure
	if !errors.As(err, &fail) || fail.Code != pa.StaleVersion {
		t.Fatalf("save_progress with old version 4: err = %v, want pa_stale_version", err)
	}
}
