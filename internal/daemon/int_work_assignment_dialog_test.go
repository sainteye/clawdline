package daemon

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// intWorkOneTmuxPane is a launcher whose every new tmux session is the one pane.
type intWorkOneTmuxPane struct{ terminal string }

func (l intWorkOneTmuxPane) ITermRunning(context.Context) (bool, error) { return false, nil }
func (l intWorkOneTmuxPane) TmuxReach(context.Context) int              { return 2 }
func (l intWorkOneTmuxPane) NewITermTab(context.Context, string) (string, error) {
	return "", errors.New("no iTerm2")
}
func (l intWorkOneTmuxPane) NewTmuxWindow(context.Context, string, string) (string, error) {
	return l.terminal, nil
}
func (l intWorkOneTmuxPane) PrepareTmuxViewer(context.Context, string) (string, error) {
	return "", errors.New("no viewer")
}
func (l intWorkOneTmuxPane) NewTmuxSession(context.Context, string, string, string) (string, error) {
	return l.terminal, nil
}
func (l intWorkOneTmuxPane) CloseTmuxSession(context.Context, string, string) (bool, error) {
	return false, nil
}

func intWorkOrchestratorScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../app/orchestrator/testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// intWorkDialogServer is a Board item and a broker whose new Codex Session is the
// test's pane, opening on Codex's update menu.
func intWorkDialogServer(t *testing.T) (*intWorkFixture, *intWorkPane, app.WorkV2View, *sync.Mutex, *string) {
	t.Helper()
	s, p, v := intWorkAssignmentServer(t, session.StateIdle)
	var mu sync.Mutex
	shown := intWorkOrchestratorScreen(t, "codex-update")
	dir := s.broker.Ledger.Dir
	s.replaceBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(s.store),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Settings:  orchestratorhttp.SettingsPort{StateDir: s.cfg.Dir},
			Processes: orchestratorhttp.ProcessPort{},
			Launcher:  intWorkOneTmuxPane{terminal: p.s.ID},
			Live:      func(context.Context) []session.Session { return []session.Session{p.s} },
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnScreen: func(_ context.Context, id string) (string, bool) {
					mu.Lock()
					defer mu.Unlock()
					return shown, id == p.s.ID
				},
				OnType: func(_ context.Context, id, text string) error {
					p.intWorkAct("type:" + id + ":" + text)
					return nil
				},
			},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			ScreenReadEvery: 10 * time.Millisecond,
		},
	}))
	s.broker.Ledger.Outbox.RootAssignmentSettled = func(ctx context.Context, _ model.RootAssignment) {
		settleAwaitedAssignments(s.Server, ctx)
	}
	return s, p, v, &mu, &shown
}

func TestALongEpicDescriptionCanOpenANewSession(t *testing.T) {
	s, _, v, _, _ := intWorkDialogServer(t)
	description := "Start here. " + strings.Repeat("角色規劃。", 2500)
	epic, err := workV2(s.Server).Create(context.Background(), app.NewWorkV2{
		ProjectID: v.Item.ProjectID, ProjectPath: v.Item.ProjectPath, Kind: work.KindEpic,
		Title: "Plan the squad", Description: description, Actor: "local",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assigned, err := s.intWorkAssign(context.Background(), epic.Item.ID, "local", epic.Item.Version,
		"new_session", "", "codex", "", nil)
	if err != nil {
		t.Fatalf("the long description prevented assignment: %v", err)
	}
	if len(assigned.Assignments) != 1 || assigned.Assignments[0].RootAssignment == "" {
		t.Fatalf("no Root Assignment was opened: %+v", assigned.Assignments)
	}
	root, err := s.broker.Coordination.RootAssignmentByID(context.Background(), assigned.Assignments[0].RootAssignment)
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Assignment.Scope) > 8192 || !utf8.ValidString(root.Assignment.Scope) ||
		!strings.Contains(root.Assignment.Scope, epic.Item.ID) || !strings.HasPrefix(root.Assignment.Scope, "Start here.") {
		t.Fatalf("the Root scope does not safely point to the full Epic: %q", root.Assignment.Scope)
	}
	current, err := workV2(s.Server).Item(context.Background(), epic.Item.ID)
	if err != nil || current.Item.Description != description {
		t.Fatalf("the Board description changed: %v", err)
	}
}

// A Board item's new Codex Session that opens on a question only the person
// may answer is not a failed assignment: the item waits, says what it waits
// on, refuses a second assignment meanwhile, and is owned by that Session once
// the person answers.
func TestABoardItemWaitsForTheDialogItsNewSessionOpenedOn(t *testing.T) {
	s, p, v, mu, shown := intWorkDialogServer(t)
	ctx := context.Background()

	waiting, err := s.intWorkAssign(ctx, v.Item.ID, "local", v.Item.Version, "new_session", "", "codex", "", nil)
	if err != nil {
		t.Fatalf("an assignment whose Session is at a dialog was refused: %v", err)
	}
	if waiting.Item.Phase != work.PhaseAssigning || waiting.Item.OwnerSession != "" ||
		waiting.Item.Condition != work.ConditionWaitingUser || waiting.Item.UserAction != app.AssignmentDialogAction {
		t.Fatalf("the waiting item = %+v", waiting.Item)
	}
	if got := p.intWorkDone(); len(got) != 0 {
		t.Fatalf("something was typed at the dialog: %v", got)
	}

	_, err = s.intWorkAssign(ctx, v.Item.ID, "local", waiting.Item.Version, "new_session", "", "claude", "", nil)
	var refusal *app.WorkError
	if !errors.As(err, &refusal) || refusal.Code != "assignment_awaiting_dialog" {
		t.Fatalf("a second assignment while the first waits: %v", err)
	}

	mu.Lock()
	*shown = intWorkOrchestratorScreen(t, "codex-composer")
	mu.Unlock()
	s.broker.Beat.Pass(ctx)

	after, err := workV2(s.Server).Item(ctx, v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Item.OwnerSession != p.s.ConversationID || after.Item.Phase != work.PhaseAssigned ||
		after.Item.Condition != "" || after.Item.UserAction != "" {
		t.Fatalf("after the person answered, the item = %+v", after.Item)
	}
	typed := p.intWorkDone()
	if len(typed) != 1 || !strings.HasPrefix(typed[0], "type:"+p.s.ID+":") || !strings.Contains(typed[0], "ASSIGNMENT.md") {
		t.Fatalf("typed %v, want the assignment line once", typed)
	}
}

// Closing the tab instead fails the assignment, and takes back the question
// the item was asking.
func TestABoardItemWhoseDialogTabIsClosedIsAFailedAssignment(t *testing.T) {
	s, p, v, _, _ := intWorkDialogServer(t)
	ctx := context.Background()
	if _, err := s.intWorkAssign(ctx, v.Item.ID, "local", v.Item.Version, "new_session", "", "codex", "", nil); err != nil {
		t.Fatal(err)
	}
	s.broker.Beat.Reading = func(context.Context) session.Inventory {
		other := session.Session{ID: "%9", Backend: session.BackendTmux, Assistant: session.AssistantClaude}
		return session.Inventory{Sessions: []session.Session{other}, Complete: true, Sources: map[string]bool{"tmux": true}}
	}
	s.broker.Beat.Pass(ctx)

	after, err := workV2(s.Server).Item(ctx, v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Item.Phase != work.PhaseCreated || after.Item.Condition != work.ConditionAssignmentFailed ||
		after.Item.UserAction != "" || after.Item.OwnerSession != "" {
		t.Fatalf("after the tab closed, the item = %+v", after.Item)
	}
	if len(after.Assignments) != 1 || after.Assignments[0].State != "failed" ||
		!strings.Contains(after.Assignments[0].Failure, "tab was closed") {
		t.Fatalf("assignments = %+v", after.Assignments)
	}
	if got := p.intWorkDone(); len(got) != 0 {
		t.Fatalf("typed %v", got)
	}
}
