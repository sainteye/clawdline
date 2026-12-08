package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// eatsTheDeadline is a process source that spends the whole of the caller's
// budget and then answers. It is the slow terminal scan, made to happen.
type intSessEatsTheDeadline struct{ inv session.Inventory }

func (p intSessEatsTheDeadline) Scan(ctx context.Context) (session.Inventory, error) {
	<-ctx.Done()
	return p.inv, nil
}

// A scan that spends the request's whole deadline must not cost the rows their
// names.
//
// This is the defect as it was measured on 2026-09-20: `/v1/sessions` carried
// an eight-second context, the terminal scan took 8.89 s of it, and the reads
// that follow — what is owed, and this daemon's own records — then ran on a
// context that was already dead. Both failed at once, the answer carried
// `obligation_list_unreadable` and `own_records_unreadable`, and every child
// card fell back to a generic name while the broker's database held the title
// the whole time.
//
// The control is the second half: read on the request's own context, the
// overlay does fail. So this test fails for the reason it names.
func TestIntSessASlowScanDoesNotCostARowItsBrokerTitle(t *testing.T) {
	s := intSessNew(t)
	st := s.store

	const terminal = "7A5C0000-0000-4000-8000-000000000009"
	const title = "一次盤點餵所有人"
	r := brokerstate.Record{ID: "7a5c0000-0000-4000-8000-000000000001", Kind: "custom", Title: title,
		Assistant: "claude", State: model.StateBriefed, CreatedAt: time.Now(),
		ChildTerminalID: terminal, ChildBackend: "iterm", SpawnedAt: time.Now()}
	body, _ := json.Marshal(r)
	if _, err := st.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: r.ID, Project: "/p",
		Assistant: "claude", State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: "h", Record: body}, nil); err != nil {
		t.Fatal(err)
	}

	row := session.Session{ID: terminal, TTY: "ttys009", Assistant: session.AssistantClaude,
		Backend: session.BackendITerm, State: session.StateIdle, PID: 4242, ConversationID: "conv-1"}
	reading := session.Inventory{Sessions: []session.Session{row}, Complete: true, Provenance: "ps",
		Sources: map[string]bool{"ps": true}}
	s.intSessConfigureInventory(app.Inventory{Process: intSessEatsTheDeadline{reading}})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	inv := s.Inventory().Read(ctx)
	if len(inv.Sessions) != 1 {
		t.Fatalf("the scan answered %d rows", len(inv.Sessions))
	}
	if ctx.Err() == nil {
		t.Fatal("the scan was meant to spend the whole deadline and did not")
	}

	// The control: on the context the scan has just emptied, this daemon's own
	// records cannot be read at all. That is the failure being fixed.
	if _, err := ownOverlay(s, ctx, []ownrecords.Live{daemonports.SessionLive(row)}); err == nil {
		t.Fatal("the control did not fail: the records were readable on a dead context")
	}

	snap := sessionsPayloadFrom(s, ctx, inv)
	if len(snap.Sessions) != 1 {
		t.Fatalf("the payload carried %d rows", len(snap.Sessions))
	}
	got := snap.Sessions[0]
	if got.Label != title {
		t.Errorf("the row is named %q; the broker's record says %q", got.Label, title)
	}
	for _, reason := range got.Closeability.Reasons {
		switch reason.Code {
		case "own_records_unreadable", "obligation_list_unreadable":
			t.Errorf("the answer says %s, but nothing about this daemon's own store was unreadable — "+
				"only the scan in front of it was slow", reason.Code)
		}
	}
}
