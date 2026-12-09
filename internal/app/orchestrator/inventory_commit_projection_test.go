package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/domain/ledger"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A settled task whose branch is absent cannot offer disposal. Its commit
// count is not part of any returned row or inventory receipt.
func TestInventoryDoesNotCountHiddenSettledCommits(t *testing.T) {
	b, ctx, repo := archivedInventory(t, 8)
	records, _, err := b.Ledger.Records(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		r.Worktree.Branch = "removed-delivery"
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.test"); err != nil {
			t.Fatal(err)
		}
		if _, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).MarkReclaim(ctx, ledger.Reclaim{Task: r.ID, Subject: resourcesvc.ReclaimWorktree, Outcome: resourcesvc.ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	trace := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	inv, err := b.Maintenance.ReadInventory(ctx, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Live)+len(inv.Unlanded)+len(inv.Droppable)+len(inv.Unreadable) != 0 {
		t.Fatalf("hidden tasks became actionable: %+v", inv)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var event struct {
			Event string   `json:"event"`
			Args  []string `json:"argv"`
		}
		if json.Unmarshal(line, &event) != nil || event.Event != "start" {
			continue
		}
		for _, arg := range event.Args {
			if arg == "rev-list" {
				t.Fatal("counted commits that cannot affect this inventory")
			}
		}
	}
}

func TestInventoryRetainsCommitBasedAdvice(t *testing.T) {
	for _, tc := range []struct {
		name            string
		landing         model.LandingState
		branch          string
		wantDo, wantWhy string
	}{
		{"empty merged disposal", model.LandingLanded, "main", beatsvc.DoDispose, beatsvc.WhyBranchEmpty},
		{"missing pending branch", model.LandingPending, "removed-delivery", beatsvc.DoLandOrAbandon, "this machine could not count what its delivery branch carries, and an unknown count is not permission"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ctx, repo := archivedInventory(t, 1)
			records, _, err := b.Ledger.Records(ctx)
			if err != nil {
				t.Fatal(err)
			}
			r := records[0]
			r.Landing = &brokerstate.Landing{State: tc.landing}
			r.Worktree.Branch = tc.branch
			if tc.landing == model.LandingLanded {
				r.Landing.Target = "main"
			}
			r.ChildTerminalID = "%77"
			r.ChildBackend = "tmux"
			if _, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).MarkReclaim(ctx, ledger.Reclaim{Task: r.ID, Subject: resourcesvc.ReclaimWorktree, Outcome: resourcesvc.ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
				t.Fatal(err)
			}
			b.Maintenance.KeepReading(reading{Sessions: map[string]session.Session{"%1": {ID: "%1"}}, Complete: true, Sources: map[string]bool{"tmux": true}})
			b.testProcesses().OnCWDs = func(context.Context) ([]string, error) { return nil, nil }
			row := b.Maintenance.Row(ctx, r, time.Now(), b.Maintenance.OccupancySnapshot(ctx))
			if row.Do != tc.wantDo || row.Why != tc.wantWhy {
				t.Fatalf("do=%s why=%q want %s %q repo=%s", row.Do, row.Why, tc.wantDo, tc.wantWhy, repo)
			}
		})
	}
}
