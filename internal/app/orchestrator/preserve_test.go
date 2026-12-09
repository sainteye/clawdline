package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func writeWorkerFile(t *testing.T, r brokerstate.Record, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Worktree.Path, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkWorkerRecovery(t *testing.T, r brokerstate.Record, want string) {
	t.Helper()
	saved := r.Preservation
	if saved == nil || saved.Branch != r.Worktree.Branch || saved.Commit == "" || r.Worktree.Head != saved.Commit {
		t.Fatalf("missing recovery on the delivery branch: %+v, worktree %+v", saved, r.Worktree)
	}
	if got := packGit(t, r.Worktree.Repository, "show", saved.Branch+":a.go"); got != strings.TrimSpace(want) {
		t.Fatalf("saved file = %q, want %q", got, want)
	}
	s := AssistantWorkSnapshotOf(r)
	if !strings.Contains(s.Result, saved.Branch) || !strings.Contains(s.Result, saved.Commit) || s.Link.DeliveryCommit != saved.Commit {
		t.Fatalf("dispatcher did not receive the recovery location: %+v", s)
	}
}

func TestBotSettlementPreservesStagedAndWorkingChanges(t *testing.T) {
	for _, name := range []string{"cancel", "review expiry", "dispatcher close", "session loss"} {
		t.Run(name, func(t *testing.T) {
			b, ctx, _, q, _ := assistantBrokerFixture(t)
			now := time.Now()
			b.Ledger.Clock = func() time.Time { return now }
			r, secret, _ := startAssistantReview(t, b, ctx, q)
			if name != "cancel" {
				sendAssistantRoundReport(t, b, ctx, r, secret, 1)
			}
			writeWorkerFile(t, r, "a.go", "staged work\n")
			packGit(t, r.Worktree.Path, "add", "a.go")
			writeWorkerFile(t, r, "a.go", "latest working file\n")
			writeWorkerFile(t, r, "new.go", "untracked work\n")
			var terminal botsvc.AssistantWorkSnapshot
			capture := func(_ context.Context, s botsvc.AssistantWorkSnapshot) error {
				if !s.Link.FinishedAt.IsZero() {
					terminal = s
					if got := packGit(t, r.Worktree.Repository, "show", r.Worktree.Branch+":a.go"); got != "latest working file" {
						t.Errorf("dispatcher received a terminal result before work was saved: %q", got)
					}
				}
				return nil
			}
			bridge := testBridge(b)
			bridge.OnWorkCompleted, bridge.OnWorkChanged = capture, capture
			wantState, endReason := model.StateSuccess, ""
			switch name {
			case "cancel":
				wantState = model.StateCancelled
				if _, err := b.Dispatch.CancelTask(ctx, r.ID, "duplicate", "test", dispatchsvc.CancelCaller{Person: true, Principal: "local"}); err != nil {
					t.Fatal(err)
				}
			case "review expiry":
				endReason = assistantReviewTimeout
				now = now.Add(pa.WorkDispatcherWaitLimit)
				b.Beat.Pass(ctx)
			case "dispatcher close":
				endReason = assistantReviewClosed
				if _, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, 1); err != nil {
					t.Fatal(err)
				}
			case "session loss":
				endReason = assistantReviewSessionEnded
				b.Beat.Reading = func(context.Context) session.Inventory {
					return session.Inventory{Sources: map[string]bool{"tmux": true}}
				}
				b.Beat.Pass(ctx)
			}
			current, _, err := b.Ledger.Record(ctx, r.ID)
			if err != nil || current.State != wantState || current.AssistantReview.EndReason != endReason {
				t.Fatalf("end %s: state=%s review=%+v err=%v", name, current.State, current.AssistantReview, err)
			}
			checkWorkerRecovery(t, current, "latest working file")
			commit := current.Preservation.Commit
			if got := packGit(t, r.Worktree.Repository, "show", commit+"^:a.go"); got != "staged work" {
				t.Errorf("original staged version is %q", got)
			}
			if got := packGit(t, r.Worktree.Repository, "show", commit+":new.go"); got != "untracked work" {
				t.Errorf("untracked file is %q", got)
			}
			if !strings.Contains(terminal.Result, commit) || !strings.HasSuffix(terminal.Link.ResultMessageID, "-end") {
				t.Errorf("terminal result didn't report the new recovery: %+v", terminal)
			}
		})
	}
}

func TestBotSettlementPreservesWorkingVersionOfForceAddedFile(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)
	writeWorkerFile(t, r, ".gitignore", "*.tmp\n")
	writeWorkerFile(t, r, "draft.tmp", "staged draft\n")
	packGit(t, r.Worktree.Path, "add", "-f", "draft.tmp")
	writeWorkerFile(t, r, "draft.tmp", "working draft\n")
	writeWorkerFile(t, r, "ignored.tmp", "outside the index\n")

	cancelled, err := b.Dispatch.CancelTask(ctx, r.ID, "preserve draft", "draft", dispatchsvc.CancelCaller{Person: true, Principal: "local"})
	if err != nil {
		t.Fatal(err)
	}
	saved := cancelled.Record.Preservation
	if saved == nil || saved.Commit == "" {
		t.Fatalf("missing recovery commit: %+v", saved)
	}
	if listing := packGit(t, r.Worktree.Repository, "ls-tree", "--name-only", saved.Commit); !strings.Contains(listing, "draft.tmp") || strings.Contains(listing, "ignored.tmp") {
		t.Fatalf("saved tree should include only the tracked draft: %q", listing)
	}
	if got := packGit(t, r.Worktree.Repository, "show", saved.Commit+":draft.tmp"); got != "working draft" {
		t.Errorf("working draft = %q", got)
	}
	if got := packGit(t, r.Worktree.Repository, "show", saved.Commit+"^:draft.tmp"); got != "staged draft" {
		t.Errorf("staged draft = %q", got)
	}
}

func TestBotSettlementSavesVerifiedPatchWhenBranchCannotAdvance(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)
	writeWorkerFile(t, r, "a.go", "keep these bytes\n")
	snap, err := b.Ledger.Resources.Git.SnapshotCheckout(ctx, r.Worktree.Path)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(r.Worktree.Repository, ".git", "refs", "heads", filepath.FromSlash(r.Worktree.Branch)+".lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := b.Beat.PreserveBotWork(ctx, r)
	if err != nil || first == nil || first.Patch == "" {
		t.Fatalf("interrupted settlement did not publish a patch: %+v %v", first, err)
	}
	cancelled, err := b.Dispatch.CancelTask(ctx, r.ID, "test recovery", "patch", dispatchsvc.CancelCaller{Person: true, Principal: "local"})
	if err != nil {
		t.Fatal(err)
	}
	saved := cancelled.Record.Preservation
	if saved == nil || saved.Commit != "" || saved.Patch != first.Patch || saved.Base != snap.Head ||
		cancelled.Record.Worktree.Head != snap.Head {
		t.Fatalf("unexpected patch receipt: %+v / %+v", saved, cancelled.Record.Worktree)
	}
	patch, err := os.ReadFile(saved.Patch)
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Ledger.Resources.Git.ApplyToTree(ctx, r.Worktree.Repository, saved.Base, patch)
	if err != nil || got != snap.Tree {
		t.Fatalf("re-applying patch gave %s, want %s: %v", got, snap.Tree, err)
	}
	if report := AssistantWorkSnapshotOf(cancelled.Record); !strings.Contains(report.Result, saved.Patch) {
		t.Fatalf("dispatcher cannot find the patch: %+v", report)
	}
}

func TestBotSettlementLeavesWorkerOpenWhenSnapshotCannotBeSaved(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)
	writeWorkerFile(t, r, ".gitattributes", "*.go filter=unverified\n")
	_, err := b.Dispatch.CancelTask(ctx, r.ID, "test recovery failure", "unsaved", dispatchsvc.CancelCaller{Person: true, Principal: "local"})
	var refusal model.Refusal
	if !errors.As(err, &refusal) || refusal.Code != "work_preservation_unavailable" {
		t.Fatalf("unsafe snapshot did not produce a typed refusal: %v", err)
	}
	if current, _, err := b.Ledger.Record(ctx, r.ID); err != nil || current.State.Terminal() || current.Preservation != nil {
		t.Fatalf("settlement raced past preservation: %+v, %v", current, err)
	}
	if launcher := b.Host.Launcher.(*recordingLauncher); len(launcher.closed) != 0 {
		t.Fatalf("unsaved worker was closed: %v", launcher.closed)
	}
	if err := os.Remove(filepath.Join(r.Worktree.Path, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	writeWorkerFile(t, r, "a.go", "safe to snapshot\n")
	cancelled, err := b.Dispatch.CancelTask(ctx, r.ID, "test recovery failure", "unsaved", dispatchsvc.CancelCaller{Person: true, Principal: "local"})
	if err != nil {
		t.Fatal(err)
	}
	checkWorkerRecovery(t, cancelled.Record, "safe to snapshot")
}

func TestBotPreservationRetryFindsExistingWIPWithoutMovingTheBranch(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)
	writeWorkerFile(t, r, "a.go", "staged version\n")
	packGit(t, r.Worktree.Path, "add", "a.go")
	writeWorkerFile(t, r, "a.go", "working version\n")
	first, err := b.Beat.PreserveBotWork(ctx, r)
	if err != nil || first == nil || first.Commit == "" {
		t.Fatalf("interrupted first settlement did not save work: %+v, %v", first, err)
	}
	cancelled, err := b.Dispatch.CancelTask(ctx, r.ID, "resume settlement", "retry", dispatchsvc.CancelCaller{Person: true, Principal: "local"})
	if err != nil || cancelled.Record.Preservation == nil || cancelled.Record.Preservation.Commit != first.Commit {
		t.Fatalf("retry did not report the original WIP: %+v, %v", cancelled.Record.Preservation, err)
	}
}
