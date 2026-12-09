package workv2

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func boardTitleFixture(t *testing.T, mode string) (*Service, context.Context) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	at := time.Unix(1_790_000_000, 0)

	// The executor tab the broker opened for the assignment: gone after the
	// crash, and its id is not the one the resumed conversation now runs in.
	a := model.RootAssignment{ID: "root-a", Assistant: "claude", ProjectDir: "/project-a",
		Label: "Board item title", State: "briefed", CreatedAt: at.Unix(), BriefedAt: at.Unix() + 5}
	body, _ := json.Marshal(a)
	var rec map[string]any
	_ = json.Unmarshal(body, &rec)
	rec["executor"] = map[string]any{"terminal_id": "OLD-TERMINAL", "backend": "iterm", "opened_at": at.Unix()}
	body, _ = json.Marshal(rec)
	if err := proposalstore.NewHandover(st.DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{ID: a.ID, State: a.State,
		Record: body, CreatedAt: at, UpdatedAt: at}, nil); err != nil {
		t.Fatal(err)
	}
	item := work.ItemV2{ID: "10000000-0000-4000-8000-0000000000b1", ProjectID: "project-a", ProjectPath: "/project-a",
		Kind: work.KindFeature, Title: "Board item title", Description: "d", Phase: work.PhaseAssigned,
		OwnerSession:     "resumed-conversation",
		DeploymentPolicy: work.DeployAgentDecides, CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1}
	if err := st.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		return tx.Assignments().CreateAssignment(work.AssignmentV2{ID: "assignment-a", WorkID: item.ID, Mode: mode,
			SessionID: "resumed-conversation", TerminalID: "OLD-TERMINAL", Assistant: "claude", State: "active", HumanActor: "local",
			RootAssignment: a.ID, CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(dir)
	svc.BindRuntime(Runtime{Store: st, Broker: daemonports.NewWorkBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
		},
	}))})
	return svc, ctx
}

func TestBoardTitlesFollowOnlyConversationsOpenedByAnAssignment(t *testing.T) {
	for _, test := range []struct {
		mode, label string
	}{
		{mode: "new_session", label: "Board item title"},
		{mode: "existing_session"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			service, ctx := boardTitleFixture(t, test.mode)
			titles, err := service.BoardTitles(ctx, "/project-a", "claude", []string{"resumed-conversation", "different-conversation"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(titles) > 1 || titles["resumed-conversation"].Label != test.label {
				t.Fatalf("Board titles: %+v", titles)
			}
			if _, ok := titles["different-conversation"]; ok {
				t.Fatal("a different conversation inherited the assignment's title")
			}
		})
	}
}
