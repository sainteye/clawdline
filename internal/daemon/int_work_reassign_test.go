package daemon

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// intWorkTwoPanes is one tmux host with two Sessions in it, recording which terminal
// each typed brief went to.
type intWorkTwoPanes struct {
	*intWorkPane
	other session.Session
}

func (p *intWorkTwoPanes) Inventory(ctx context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Sessions: []session.Session{p.s, p.other}}, nil
}

func (p *intWorkTwoPanes) Send(ctx context.Context, s session.Session, text string) error {
	p.intWorkAct("send:" + s.ID + ":" + text)
	return nil
}

func intWorkReassignServer(t *testing.T) (*intWorkFixture, *intWorkTwoPanes, app.WorkV2View) {
	t.Helper()
	s, p, v := intWorkAssignmentServer(t, session.StateIdle)
	two := &intWorkTwoPanes{intWorkPane: p, other: session.Session{ID: "%5", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		CWD: p.s.CWD, ConversationID: "10000000-0000-4000-8000-000000000005", State: session.StateIdle}}
	hosts := []ports.TerminalHost{two}
	dir := s.broker.Ledger.Dir
	s.ConfigureInventory(app.Inventory{Terminals: hosts, Screen: two})
	s.replaceBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(s.store),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Settings:  orchestratorhttp.SettingsPort{StateDir: s.cfg.Dir},
			Processes: orchestratorhttp.ProcessPort{},
		},
	}))
	return s, two, v
}

// The person moves an item a Session is already working on to another
// Session: the new one owns it in the same phase, with its steps kept, and is
// told it is taking over; the old one is told to stop and can no longer move
// the item.
func TestThePersonMovesAnAssignedItemToAnotherSession(t *testing.T) {
	s, p, v := intWorkReassignServer(t)
	ctx := context.Background()
	first, err := s.intWorkAssign(ctx, v.Item.ID, "local", v.Item.Version, "existing_session", p.s.ID, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	working, err := workV2(s.Server).Advance(ctx, v.Item.ID, app.AdvanceWorkV2{ExpectedVersion: first.Item.Version,
		SessionID: p.s.ConversationID, Next: work.PhaseImplementing, Actor: p.s.ConversationID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.acts = nil

	moved, err := s.intWorkAssign(ctx, v.Item.ID, "local", working.Item.Version, "existing_session", p.other.ID, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Item.OwnerSession != p.other.ConversationID || moved.Item.Phase != work.PhaseImplementing {
		t.Fatalf("reassigned item = %+v", moved.Item)
	}
	after, err := workV2(s.Server).Item(ctx, v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	active := []string{}
	for _, a := range after.Assignments {
		if a.State == "active" {
			active = append(active, a.SessionID)
		}
	}
	if len(active) != 1 || active[0] != p.other.ConversationID {
		t.Fatalf("active assignments = %v, want only the new Session", active)
	}

	sent := p.intWorkDone()
	var toOld, toNew string
	for _, line := range sent {
		switch {
		case strings.HasPrefix(line, "send:"+p.s.ID+":"):
			toOld = line
		case strings.HasPrefix(line, "send:"+p.other.ID+":"):
			toNew = line
		}
	}
	if !strings.Contains(toNew, "reassigned Board item "+v.Item.ID) || !strings.Contains(toNew, "phase implementing") ||
		!strings.Contains(toNew, "before starting over") {
		t.Fatalf("new owner brief = %q (all: %v)", toNew, sent)
	}
	if !strings.Contains(toOld, "moved Board item "+v.Item.ID) || !strings.Contains(toOld, "no longer yours") {
		t.Fatalf("previous owner notice = %q (all: %v)", toOld, sent)
	}

	// Any Session may still move an open item on; that does not take the
	// item back from its new owner (2026-11-29).
	advanced, err := workV2(s.Server).Advance(ctx, v.Item.ID, app.AdvanceWorkV2{ExpectedVersion: moved.Item.Version,
		SessionID: p.s.ConversationID, Next: work.PhaseVerifying, Actor: p.s.ConversationID}, nil)
	if err != nil || advanced.Item.Phase != work.PhaseVerifying || advanced.Item.OwnerSession != moved.Item.OwnerSession {
		t.Fatalf("the previous owner's advance: %+v %v", advanced.Item, err)
	}
}

// Choosing the Session that already owns the item is refused by name and
// changes nothing: reminding it is a separate action.
func TestReassigningAnItemToItsOwnerIsRefused(t *testing.T) {
	s, p, v := intWorkReassignServer(t)
	ctx := context.Background()
	first, err := s.intWorkAssign(ctx, v.Item.ID, "local", v.Item.Version, "existing_session", p.s.ID, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	p.acts = nil
	_, err = s.intWorkAssign(ctx, v.Item.ID, "local", first.Item.Version, "existing_session", p.s.ID, "", "", nil)
	var refusal *app.WorkError
	if !errors.As(err, &refusal) || refusal.Code != "assignment_unchanged" {
		t.Fatalf("same-owner assignment: %v", err)
	}
	after, err := workV2(s.Server).Item(ctx, v.Item.ID)
	if err != nil || after.Item.Version != first.Item.Version || len(after.Assignments) != 1 {
		t.Fatalf("a refused reassignment wrote %+v %v", after, err)
	}
	if got := p.intWorkDone(); len(got) != 0 {
		t.Fatalf("a refused reassignment typed %v", got)
	}
}
