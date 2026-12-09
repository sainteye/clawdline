package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

// W8: the routes a machine needs before the Swift app can be stopped — the
// landing list and a root's own notification, as far as the broker decides
// them.

// The landing list names every pending landing once, oldest first, with its
// write set and who owes it; an undecodable record refuses the list rather
// than shortening it.
func TestTheLandingListNamesEveryPendingLanding(t *testing.T) {
	b, ctx := newTestBroker(t)
	older := "e8000001-0000-4000-8000-000000000001"
	newer := "e8000002-0000-4000-8000-000000000002"
	quiet := "e8000003-0000-4000-8000-000000000003"
	for i, id := range []string{older, newer, quiet} {
		claims := []string{"a.go"}
		if id == quiet {
			// Nothing reserved and no checkout: nothing to land.
			claims = []string{}
		}
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Title: "t", State: model.StateBriefed,
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second), Claims: claims,
			Root: &model.RootRef{SessionID: rootConversation, Assistant: "claude", Label: "root"}}
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.briefed"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Dispatch.Settle(ctx, id, model.StateSuccess, "done", nil); err != nil {
			t.Fatal(err)
		}
	}
	rd := beatsvc.LandingReading{Processes: true, Sessions: []beatsvc.LandingSession{
		{TerminalID: "%1", Assistant: "claude", ConversationID: rootConversation, WorkState: "working"},
	}}
	rows, err := b.Maintenance.PendingLandings(ctx, rd)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Record.ID != older || rows[1].Record.ID != newer {
		ids := []string{}
		for _, r := range rows {
			ids = append(ids, r.Record.ID)
		}
		t.Fatalf("rows %v, want the two that owe a landing, oldest first", ids)
	}
	first := rows[0]
	if len(first.Paths) != 1 || first.Paths[0] != "a.go" || first.RootKey == "" {
		t.Fatalf("paths %v root key %q", first.Paths, first.RootKey)
	}
	if first.Ownership.Subject != "root" || first.Ownership.Status != beatsvc.OwnershipObservedWorking ||
		first.Ownership.Reason != "exact_root_observation" || first.Ownership.WorkState != "working" {
		t.Fatalf("ownership %+v", first.Ownership)
	}

	// Control: the same list with one record nobody can decode is not a
	// shorter list. Read by a broker that has not decoded it before — a
	// restarted daemon — because this one keeps the rows it has decoded.
	corrupt(t, b.Ledger.Dir, newer)
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     b.Ledger.Store,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks},
			Dir:       b.Ledger.Dir,
		},
	})
	if _, err := restarted.Maintenance.PendingLandings(ctx, rd); refusalCode(err) != "landings_incomplete" {
		t.Fatalf("an unreadable record: %v, want landings_incomplete", err)
	}
}

// Who owes a landing is placed by an exact match only, and "not running" is
// said only where the reading can prove it.
func TestALandingsOwnerIsPlacedOnlyOnExactEvidence(t *testing.T) {
	root := &model.RootRef{SessionID: rootConversation, Assistant: "claude"}
	done := brokerstate.Record{ID: "r", State: model.StateSuccess, Root: root}
	running := brokerstate.Record{ID: "x", State: model.StateBriefed, Assistant: "claude", ChildTerminalID: "%7", Root: root}
	here := beatsvc.LandingSession{TerminalID: "%1", Assistant: "claude", ConversationID: rootConversation, WorkState: "ready"}
	other := beatsvc.LandingSession{TerminalID: "%2", Assistant: "claude", ConversationID: "0ther000-0000-4000-8000-000000000000", WorkState: "working"}
	child := beatsvc.LandingSession{TerminalID: "%7", Assistant: "claude", ConversationID: "c41d0000-0000-4000-8000-000000000000", WorkState: "waiting_you"}
	cases := []struct {
		name           string
		r              brokerstate.Record
		rd             beatsvc.LandingReading
		status, reason string
	}{
		{"root here, idle", done, beatsvc.LandingReading{Sessions: []beatsvc.LandingSession{here, other}}, beatsvc.OwnershipObservedReady, "exact_root_observation"},
		{"root twice", done, beatsvc.LandingReading{Sessions: []beatsvc.LandingSession{here, here}}, beatsvc.OwnershipUnknown, "root_observation_ambiguous"},
		{"root absent, table complete, all named", done, beatsvc.LandingReading{Processes: true, Sessions: []beatsvc.LandingSession{other}}, beatsvc.OwnershipNotObserved, "root_absent_from_complete_inventory"},
		// Controls for the one absence verdict: each missing condition turns it back to unknown.
		{"root absent, table incomplete", done, beatsvc.LandingReading{Sessions: []beatsvc.LandingSession{other}}, beatsvc.OwnershipUnknown, "session_inventory_incomplete"},
		{"root absent, someone unnamed", done, beatsvc.LandingReading{Processes: true, Anonymous: true, Sessions: []beatsvc.LandingSession{other}}, beatsvc.OwnershipUnknown, "session_inventory_incomplete"},
		{"no root recorded", brokerstate.Record{ID: "n", State: model.StateSuccess}, beatsvc.LandingReading{Processes: true}, beatsvc.OwnershipUnknown, "root_identity_missing"},
		{"executor seen", running, beatsvc.LandingReading{Sessions: []beatsvc.LandingSession{child}}, beatsvc.OwnershipObservedOther, "exact_executor_observation"},
		{"executor not seen", running, beatsvc.LandingReading{Processes: true, Sessions: []beatsvc.LandingSession{other}}, beatsvc.OwnershipTaskStillLive, "live_task_without_exact_executor_observation"},
	}
	for _, c := range cases {
		got := beatsvc.LandingOwnershipOf(c.r, c.rd)
		if got.Status != c.status || got.Reason != c.reason {
			t.Errorf("%s: %s/%s, want %s/%s", c.name, got.Status, got.Reason, c.status, c.reason)
		}
	}
}

// A root's own notification: the person's switch, the fields, a machine with
// nothing subscribed, and the one hourly allowance it shares with every
// child's.
func TestARootsNotificationSpendsTheSameHourlyAllowance(t *testing.T) {
	b, ctx := newTestBroker(t)
	if _, err := b.MachineNotify(ctx, "t", "b", ""); refusalCode(err) != "not_subscribed" {
		t.Fatalf("no push at all: %v", err)
	}
	var pushed []string
	b.testNotifications().OnPush = func(_ context.Context, title, _, terminal, tag string) (int, int, error) {
		pushed = append(pushed, title+"|"+terminal+"|"+tag)
		return 1, 0, nil
	}
	if _, err := b.MachineNotify(ctx, "", "b", ""); refusalCode(err) != "bad_request" {
		t.Fatalf("an empty title: %v", err)
	}
	out, err := b.MachineNotify(ctx, "landed", "W8 is on main", "%4")
	if err != nil || out.Sent != 1 {
		t.Fatalf("sent %+v, %v", out, err)
	}
	if len(pushed) != 1 || pushed[0] != "Clawdline: landed|%4|agent-root" {
		t.Fatalf("pushed %v", pushed)
	}
	perTask, perHour, err := testSQLite(b.Ledger.Store).Tasks.Broker.NotificationCounts(ctx, machineNotifyTask)
	if err != nil || perTask != 1 || perHour != 1 {
		t.Fatalf("recorded under no task: %d, this hour %d, %v", perTask, perHour, err)
	}

	// Twenty-nine more from children fill the hour; the root's next is refused.
	for i := 0; i < notifyHourLimit-1; i++ {
		if _, _, err := testSQLite(b.Ledger.Store).Tasks.Broker.RecordNotification(ctx, "e8000009-0000-4000-8000-000000000009", "t", "b"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.MachineNotify(ctx, "t", "b", ""); refusalCode(err) != "rate_limited" {
		t.Fatalf("a full hour: %v", err)
	}

	// The switch is asked first, of both routes.
	b.testNotifications().OnNotifyEnabled = func() bool { return false }
	if _, err := b.MachineNotify(ctx, "t", "b", ""); refusalCode(err) != "agent_notify_disabled" {
		t.Fatalf("switched off, root: %v", err)
	}
	id := "e800000a-0000-4000-8000-00000000000a"
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Title: "t", State: model.StateBriefed,
		CreatedAt: time.Now(), Claims: []string{}, Root: &model.RootRef{SessionID: rootConversation, Assistant: "claude"}}
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.queued"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AgentNotify(ctx, id, "s", "t", "b"); refusalCode(err) != "agent_notify_disabled" {
		t.Fatalf("switched off, child: %v", err)
	}
	if len(pushed) != 1 {
		t.Fatalf("pushed while refused: %v", pushed)
	}
}
