package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

func TestSquadDispatchRequiresBoundActorAndHonorsDisabledRole(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	project := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	scope, ok := projects.ResolveScope(project)
	if !ok {
		t.Fatal("project scope unavailable")
	}
	document, err := json.Marshal(map[string]string{
		"definition_id": "clawdline.persona.product-manager", "scope_id": scope.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	launch, err := squadstore.NewLaunch(st.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(st.DB()).RecordSquadTerminal(ctx, launch.ID, "terminal-a"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(st.DB()).BindSquadConversation(ctx, launch.ID, "conversation-a"); err != nil {
		t.Fatal(err)
	}
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			SquadActorRequired: true,
			Squad: &brokerstate.SquadPortFuncs{
				OnAutoDispatchEnabled: func(context.Context) (bool, error) { return true, nil },
				OnAutoAssignable: func(_ context.Context, persona, path string) (bool, error) {
					if persona != "frontend" || path != project {
						t.Fatalf("unexpected candidate: %q %q", persona, path)
					}
					return false, nil
				},
			},
		},
	})
	record := brokerstate.Record{
		ProjectDir:          project,
		Root:                &model.RootRef{SessionID: "conversation-a", ProjectDir: project},
		RecordLaunchOptions: brokerstate.RecordLaunchOptions{Persona: "frontend"},
	}
	check := func(capability, terminal, conversation, wantCode string) {
		t.Helper()
		record.Root.SessionID = conversation
		err := b.Dispatch.CheckSquadDispatchActor(ctx, dispatchsvc.DispatchRequest{ActorCapability: capability}, record, terminal)
		ref, ok := err.(model.Refusal)
		if !ok || ref.Code != wantCode {
			t.Fatalf("actor refusal = %v; want %s", err, wantCode)
		}
	}
	check("", "terminal-a", "conversation-a", "session_actor_required")
	check(launch.ActorCapability, "terminal-b", "conversation-a", "session_actor_required")
	check(launch.ActorCapability, "terminal-a", "conversation-b", "session_actor_required")
	check(launch.ActorCapability, "terminal-a", "conversation-a", "persona_disabled_for_auto_assignment")
	b.testSquad().OnAutoDispatchEnabled = func(context.Context) (bool, error) { return false, nil }
	check(launch.ActorCapability, "terminal-a", "conversation-a", "squad_auto_dispatch_disabled")
	b.testSquad().OnAutoDispatchEnabled = func(context.Context) (bool, error) { return true, nil }

	record.Persona = ""
	record.Root.SessionID = "conversation-a"
	if err := b.Dispatch.CheckSquadDispatchActor(ctx, dispatchsvc.DispatchRequest{ActorCapability: launch.ActorCapability}, record, "terminal-a"); err != nil {
		t.Fatalf("dispatch without role candidate: %v", err)
	}
	if err := b.Dispatch.CheckSquadDispatchActor(ctx, dispatchsvc.DispatchRequest{}, record, "legacy-terminal"); err != nil {
		t.Fatalf("legacy Session dispatch: %v", err)
	}
	record.Root.SessionID = "new-conversation"
	if err := b.Dispatch.CheckSquadDispatchActor(ctx, dispatchsvc.DispatchRequest{}, record, "terminal-a"); err != nil {
		t.Fatalf("new Session on reused bound terminal: %v", err)
	}
	check(launch.ActorCapability, "terminal-a", "new-conversation", "session_actor_required")
	pending, err := squadstore.NewLaunch(st.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(st.DB()).RecordSquadTerminal(ctx, pending.ID, "pending-terminal"); err != nil {
		t.Fatal(err)
	}
	check("", "pending-terminal", "conversation-a", "session_actor_required")
}

func TestSquadDispatchAllowsCrossProjectRoles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	project := filepath.Join(dir, "project")
	other := filepath.Join(dir, "other")
	for _, path := range []string{project, other} {
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	scope, _ := projects.ResolveScope(project)
	document, _ := json.Marshal(map[string]string{"definition_id": "clawdline.persona.product-manager", "scope_id": scope.ID})
	launch, err := squadstore.NewLaunch(st.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(st.DB()).RecordSquadTerminal(ctx, launch.ID, "terminal-a"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(st.DB()).BindSquadConversation(ctx, launch.ID, "conversation-a"); err != nil {
		t.Fatal(err)
	}
	var checkedProject string
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			SquadActorRequired: true,
			Squad: &brokerstate.SquadPortFuncs{
				OnAutoDispatchEnabled: func(context.Context) (bool, error) { return true, nil },
				OnAutoAssignable: func(_ context.Context, persona, path string) (bool, error) {
					if persona != "frontend" {
						t.Fatalf("unexpected role: %q", persona)
					}
					checkedProject = path
					return true, nil
				},
			},
		},
	})
	for _, tc := range []struct{ name, project, nested, want string }{
		{"same without nested", project, "", ""},
		{"same with nested", project, project, ""},
		{"cross project", other, "", ""},
		{"cross project with nested", other, other, ""},
		{"conflicting nested", project, other, "bad_task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkedProject = ""
			root, _ := json.Marshal(map[string]any{"session_id": "conversation-a", "assistant": "claude", "project_dir": tc.nested})
			p := 1
			claims := []string{}
			record, err := b.Dispatch.Admit("11111111-1111-4111-8111-111111111111", draft{Protocol: &p, TaskID: "11111111-1111-4111-8111-111111111111", Assistant: "claude", Persona: json.RawMessage(`"frontend"`), ProjectDir: tc.project, Title: "Do the thing", Instructions: "Do it", Claims: &claims, Root: (*json.RawMessage)(&root)}, false, false)
			if err == nil {
				err = b.Dispatch.CheckSquadDispatchActor(ctx, dispatchsvc.DispatchRequest{ActorCapability: launch.ActorCapability}, record, "terminal-a")
			}
			if tc.want == "" && checkedProject != tc.project {
				t.Fatalf("role settings checked for %q, want target %q", checkedProject, tc.project)
			}
			if got := refusalCode(err); got != tc.want {
				t.Fatalf("refusal = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}
