package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botRootFor stores a Bot-opened Root Assignment whose executor is the
// pane's current process, as the broker records one it briefed.
func intSessBotRootFor(t *testing.T, s *Server, p *intSessPane, terminal, id string) model.RootAssignment {
	t.Helper()
	start := ownrecords.ProcessStart(p.s.PID)
	if start.IsZero() {
		t.Fatal("the test process has no readable start time")
	}
	a := model.RootAssignment{ID: id, RequestID: "request-" + id, Assistant: string(p.s.Assistant), Label: "Integrate",
		State: model.AssignmentBriefed, Ownership: "independent_root", CreatedAt: start.Unix() - 5,
		BriefedAt: start.Unix() + 1,
		BotOwner: &model.RootBotOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "machine", BotID: "atlas"},
			ConversationID: "bot-chat", BindingID: "binding", Generation: 1,
			Project: pa.ProjectScope{MachineID: "machine", ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}}, BotName: "Dispatcher"}}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	// The executor carries unexported launch fields, so it is written as
	// the stored JSON shape.
	var record map[string]any
	_ = json.Unmarshal(raw, &record)
	record["executor"] = map[string]any{"terminal_id": terminal, "backend": string(p.s.Backend), "opened_at": start.Unix() - 5}
	raw, _ = json.Marshal(record)
	now := time.Now()
	if err := proposalstore.NewHandover(s.broker.Ledger.Store.Events.(*store.Store).DB()).CreateOpened(t.Context(), ledger.TableRootAssignments,
		ledger.Opened{ID: id, State: a.State, Record: raw, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.broker.Coordination.RootAssignmentByID(t.Context(), id)
	if err != nil || got.Executor == nil {
		t.Fatalf("stored Root = %+v %v", got, err)
	}
	return got
}

func intSessExplicitCloseActor(t *testing.T, s *Server, repo string, fence pa.Fence) pa.AssistantExecutionActor {
	t.Helper()
	auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
			return botsvc.AssistantCurrent{
				Fence: fence, Source: pa.SourceStatus{MachineID: fence.Key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
				Feature: pa.FeatureState{Enabled: true}, Project: pa.ProjectResolution{Scope: fence.Project, Directory: repo, Current: true, Available: true},
				ActiveTurnID: "turn", DispatchAllowed: true, Assistant: "claude",
			}, nil
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.broker.Bots.AssistantAuthority = auth
	actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return actor
}
