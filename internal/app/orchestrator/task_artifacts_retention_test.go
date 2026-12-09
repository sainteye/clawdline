package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/domain/taskresource"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

// artifactTask is a finished child whose artifacts/ holds one file.
func artifactTask(t *testing.T, change func(*brokerstate.Record)) (*Broker, brokerstate.Record, string) {
	t.Helper()
	b, ctx, r, _ := cacheTask(t, "%child", false)
	r.Gate = nil
	if change != nil {
		change(&r)
	}
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.fixture", func(x *brokerstate.Record) error { *x = r; return nil }); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.Dir, "artifacts", "evidence.txt")
	if err := os.WriteFile(file, []byte("kept for 30 days"), 0o600); err != nil {
		t.Fatal(err)
	}
	return b, r, file
}

func sweepArtifactsAt(t *testing.T, b *Broker, at time.Time) resourcesvc.ReclaimDecision {
	t.Helper()
	b.Ledger.Clock = func() time.Time { return at }
	rep, err := b.Maintenance.Reclaim(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rep.Decisions {
		if d.Subject == resourcesvc.ReclaimTaskArtifacts {
			return d
		}
	}
	return resourcesvc.ReclaimDecision{}
}

func TestSettledTaskArtifactsGoAfterThirtyDaysAndTheRecordSaysSo(t *testing.T) {
	for _, state := range []model.State{model.StateSuccess, model.StateFailure, model.StateCancelled, model.StateSpawnFailed} {
		t.Run(string(state), func(t *testing.T) {
			b, r, file := artifactTask(t, func(r *brokerstate.Record) { r.State = state })
			if d := sweepArtifactsAt(t, b, r.FinishedAt.Add(29*24*time.Hour)); d.Subject != "" {
				t.Fatalf("29 days: a decision was made about young artifacts: %+v", d)
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal("artifacts removed at 29 days", err)
			}
			if _, ok := b.ResourceService().ArtifactsExpired(t.Context(), r.ID); ok {
				t.Fatal("29 days: recorded as expired")
			}
			d := sweepArtifactsAt(t, b, r.FinishedAt.Add(31*24*time.Hour))
			if d.Outcome != resourcesvc.ReclaimRemoved || d.Reason != resourcesvc.WhyArtifactRetention || d.Bytes <= 0 {
				t.Fatalf("31 days: %+v", d)
			}
			if _, err := os.Stat(filepath.Join(r.Dir, "artifacts")); !os.IsNotExist(err) {
				t.Fatal("expired artifacts survived", err)
			}
			for _, kept := range []string{"result.json"} {
				if _, err := os.Stat(filepath.Join(r.Dir, kept)); err != nil {
					t.Fatalf("%s went with the artifacts: %v", kept, err)
				}
			}
			row, ok := b.ResourceService().ArtifactsExpired(t.Context(), r.ID)
			if !ok || row.Outcome != resourcesvc.ReclaimRemoved || row.Reason != resourcesvc.WhyArtifactRetention {
				t.Fatalf("the removal is not recorded as an expiry: %+v %v", row, ok)
			}
			current, _, err := b.Ledger.Record(t.Context(), r.ID)
			if err != nil || current.Result == nil || current.Result.Summary != "Saved fixture completion" {
				t.Fatalf("summary lost: %+v %v", current.Result, err)
			}
			// A later sweep finds nothing to decide and leaves the record.
			if d := sweepArtifactsAt(t, b, r.FinishedAt.Add(40*24*time.Hour)); d.Subject != "" {
				t.Fatalf("a removed directory was decided about again: %+v", d)
			}
			if _, ok := b.ResourceService().ArtifactsExpired(t.Context(), r.ID); !ok {
				t.Fatal("expiry record lost by a later sweep")
			}
		})
	}
}

func TestTaskArtifactsStayWhenAnyAnswerIsMissing(t *testing.T) {
	cases := map[string]struct {
		change func(*brokerstate.Record)
		setup  func(*testing.T, *Broker, brokerstate.Record)
		why    string
	}{
		"landing pending": {change: func(r *brokerstate.Record) {
			r.Worktree = &brokerstate.Worktree{Path: filepath.Join(t.TempDir(), "gone")}
			r.Landing = &brokerstate.Landing{State: model.LandingPending}
		}, why: resourcesvc.WhyLandingUnsettled},
		"branch without a landing record": {change: func(r *brokerstate.Record) {
			r.Worktree = &brokerstate.Worktree{Path: filepath.Join(t.TempDir(), "gone")}
		}, why: resourcesvc.WhyLandingUnsettled},
		"end time unknown": {change: func(r *brokerstate.Record) { r.FinishedAt = time.Time{} }, why: resourcesvc.WhyEndUnknown},
		"timeout":          {change: func(r *brokerstate.Record) { r.State = model.StateTimeout }, why: resourcesvc.WhyLive},
		"pinned": {setup: func(t *testing.T, b *Broker, r brokerstate.Record) {
			id := uuid.NewString()
			if err := usagestore.NewResource(testSQLite(b.Ledger.Store).DB()).RegisterTaskResource(t.Context(), taskresource.Resource{ID: id, Generation: uuid.NewString(),
				Owner: taskresource.Owner{Kind: "task", ID: r.ID, Project: t.TempDir()}, Class: taskresource.Artifact,
				RelativePath: id, Identity: "synthetic:pinned", CreatedAt: time.Now().Unix(), Pinned: true}); err != nil {
				t.Fatal(err)
			}
		}, why: resourcesvc.WhyPinned},
		"being read": {setup: func(t *testing.T, b *Broker, r brokerstate.Record) {
			b.testProcesses().OnUses = func(_ context.Context, path string) string {
				if filepath.Base(path) == "artifacts" {
					return "present"
				}
				return "absent"
			}
		}, why: resourcesvc.WhyOwnerPresent},
		"readers unknown": {setup: func(t *testing.T, b *Broker, r brokerstate.Record) {
			b.testProcesses().OnUses = func(context.Context, string) string { return "unknown" }
		}, why: resourcesvc.WhyOwnerUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b, r, file := artifactTask(t, c.change)
			if c.setup != nil {
				c.setup(t, b, r)
			}
			at := time.Now().Add(60 * 24 * time.Hour)
			d := sweepArtifactsAt(t, b, at)
			if c.why == resourcesvc.WhyLive {
				if d.Outcome != resourcesvc.ReclaimKept || d.Reason != resourcesvc.WhyLive {
					t.Fatalf("decision %+v, want kept %s", d, c.why)
				}
			} else if d.Outcome != resourcesvc.ReclaimKept || d.Reason != c.why {
				t.Fatalf("decision %+v, want kept %s", d, c.why)
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal("artifacts removed without every answer", err)
			}
			if _, ok := b.ResourceService().ArtifactsExpired(t.Context(), r.ID); ok {
				t.Fatal("recorded as expired while kept")
			}
		})
	}
}
