package orchestrator

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// WorkAutoCloseReadOnlyReady reports whether a Bot child with auto_close
// enabled declared no writes, produced no commits past its base, and reported
// success with close.decision="ready" while awaiting dispatcher review.
// Such a task is NOT blocked: it auto-closes once the dispatcher review turn
// completes (or after the idle grace when review is off).
func WorkAutoCloseReadOnlyReady(r brokerstate.Record) bool {
	if !r.BotWorker() || (r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose) ||
		!r.AwaitingDispatcher() || r.AssistantReview.Pending != "" || r.AssistantReview.DeliveryUnknown ||
		r.Result == nil || r.Result.Status != "success" || !session.ReportCloseAllowsCheck(r.Result.CloseDecision()) || r.Worktree == nil {
		return false
	}
	if r.Worktree.Head != "" && r.Worktree.Head != r.Worktree.Base {
		return false
	}
	declared, known := r.DeclaredWrites()
	return known && len(declared) == 0 && r.Worktree.Base != ""
}

// WorkAutoCloseChildBlocker describes cheap checks that can be included in the
// report itself, before an idle sweep can inspect the live execution and Git.
func WorkAutoCloseChildBlocker(r brokerstate.Record) string {
	if r.Result == nil || !session.ReportCloseAllowsCheck(r.Result.CloseDecision()) {
		return ""
	}
	if r.ChildCloseScheduled() {
		if !brokerstate.ChildExplicitCloseSettledLanding(r) {
			return "work_landing_pending"
		}
		return ""
	}
	switch {
	case r.AssistantOwner != nil && r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose:
		return "work_auto_close_disabled"
	case r.AwaitingDispatcher() || !r.WorkCloseReviewSettled():
		if r.Result.Status != "success" {
			return "work_report_unsuccessful"
		}
		if WorkAutoCloseReadOnlyReady(r) {
			return ""
		}
		return "work_report_dispatcher_pending"
	case !brokerstate.ChildExplicitCloseSettledLanding(r):
		return "work_landing_pending"
	default:
		return ""
	}
}

func WorkAutoCloseChildReady(r brokerstate.Record) bool {
	if !r.BotWorker() || !r.ChildCloseSettled() {
		return false
	}
	if r.ChildCloseScheduled() {
		return true
	}
	return (r.AssistantOwner.AutoClose == nil || *r.AssistantOwner.AutoClose) &&
		r.State == model.StateSuccess &&
		r.Result != nil && r.Result.Status == "success" &&
		session.ReportCloseAllowsCheck(r.Result.CloseDecision())
}

func (b *Broker) RequestBotChildClose(ctx context.Context, expected brokerstate.Record) error {
	_, err := b.Ledger.Mutate(ctx, expected.ID, "task.close_requested", func(r *brokerstate.Record) error {
		if !r.BotWorker() || !r.ChildCloseSettled() || r.ChildTerminalID != expected.ChildTerminalID ||
			r.ChildConversationID != expected.ChildConversationID || !r.WorkCloseReportAt().Equal(expected.WorkCloseReportAt()) ||
			r.ReportedInputRevision != r.WorkInputRevision {
			return brokerstate.AssistantFailure(pa.ContextStale, "work_report_changed_or_in_grace")
		}
		if r.ChildCloseScheduled() {
			return brokerstate.ErrUnchanged
		}
		r.CloseRequestedFor = expected.WorkCloseReportAt()
		return nil
	})
	return err
}

func (b *Broker) ClearBotChildClose(ctx context.Context, id string, reportAt time.Time) error {
	_, err := b.Ledger.Mutate(ctx, id, "task.close_request_settled", func(r *brokerstate.Record) error {
		if !r.CloseRequestedFor.Equal(reportAt) {
			return brokerstate.ErrUnchanged
		}
		r.CloseRequestedFor = time.Time{}
		return nil
	})
	return err
}

// ProveWorkAutoCloseChild checks the present checkout and branch, not just the
// head kept by a past landing. A commit added since delivery is new work. Once
// a landed or nothing_to_land delivery's branch and worktree have both been
// cleanly removed, ancestry of the recorded commits on the target still proves
// nothing unlanded remains.
func (b *Broker) ProveWorkAutoCloseChild(ctx context.Context, r brokerstate.Record) string {
	w, landing := r.Worktree, r.Landing
	if b.Ledger.Resources.Git == nil || w == nil || landing == nil || w.Repository == "" || w.Path == "" {
		return "work_landing_unknown"
	}
	if landing.State == model.LandingNothingToLand {
		if w.Base == "" {
			return "work_landing_unknown"
		}
		if !w.Detached {
			if w.Branch == "" {
				return "work_landing_unknown"
			}
			if _, code := b.proveChildBranch(ctx, w, w.Base); code != "" {
				return code
			}
		}
		target, code := b.workAutoCloseTarget(ctx, w.Repository)
		if code != "" {
			return code
		}
		return b.proveChildCheckoutOrRemoved(ctx, w.Repository, w.Path, target, w.Base)
	}
	if landing.State == model.LandingAbandoned {
		if r.State != model.StateFailure {
			return "work_landing_pending"
		}
		expectedHead := landing.DeliveryHead
		if expectedHead == "" {
			if w.Base == "" {
				return "work_landing_unknown"
			}
			if !w.Detached {
				if w.Branch == "" {
					return "work_landing_unknown"
				}
				head := b.Maintenance.DeliveryHead(ctx, w)
				if !head.Known {
					return "work_branch_unreadable"
				}
				if head.Commit != "" && head.Commit != w.Base {
					return "work_landing_unknown"
				}
			}
			expectedHead = w.Base
		}
		if !w.Detached {
			if w.Branch == "" {
				return "work_landing_unknown"
			}
			if _, code := b.proveChildBranch(ctx, w, expectedHead); code != "" {
				return code
			}
		}
		return b.proveAbandonedCheckoutOrRemoved(ctx, w.Repository, w.Path, expectedHead)
	}
	if landing.State != model.LandingLanded {
		return "work_landing_pending"
	}
	if w.Detached || w.Branch == "" || landing.Commit == "" || landing.DeliveryHead == "" ||
		landing.Repo != w.Repository {
		return "work_landing_unknown"
	}
	if _, code := b.proveChildBranch(ctx, w, landing.DeliveryHead); code != "" {
		return code
	}
	target, code := b.workAutoCloseTarget(ctx, w.Repository)
	if code != "" {
		return code
	}
	if landing.Target != target {
		return "work_landing_pending"
	}
	return b.proveChildCheckoutOrRemoved(ctx, w.Repository, w.Path, target, landing.DeliveryHead, landing.Commit)
}

func (b *Broker) proveChildBranch(ctx context.Context, w *brokerstate.Worktree, expectedHead string) (deleted bool, code string) {
	head := b.Maintenance.DeliveryHead(ctx, w)
	if !head.Known {
		return false, "work_branch_unreadable"
	}
	if head.Commit == "" {
		return true, ""
	}
	if head.Commit != expectedHead {
		return false, "work_branch_moved"
	}
	return false, ""
}

func (b *Broker) proveChildCheckoutOrRemoved(ctx context.Context, repo, path, target, expectedHead string, commits ...string) string {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return proveCommitsOnTarget(ctx, b.Ledger.Resources.Git, repo, target, append(commits, expectedHead)...)
	} else if err != nil {
		return "work_checkout_unknown"
	}
	return b.proveCleanTargetCheckout(ctx, repo, path, target, expectedHead, commits...)
}

func (b *Broker) proveAbandonedCheckoutOrRemoved(ctx context.Context, repo, path, expectedHead string) string {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return ""
	} else if err != nil {
		return "work_checkout_unknown"
	}
	g := b.Ledger.Resources.Git
	gotRepo, err := g.Toplevel(ctx, path)
	if err != nil || gotRepo != repo {
		return "work_checkout_unknown"
	}
	clean, known := g.CleanForClose(ctx, path)
	if !known {
		return "work_checkout_unknown"
	}
	if !clean {
		return "work_checkout_dirty"
	}
	head, err := g.ResolveCommit(ctx, path, "HEAD")
	if err != nil || head != expectedHead {
		return "work_checkout_head_changed"
	}
	return ""
}

// RemoveClosedBotChildWorktree runs the shared worktree reclamation safeguards
// immediately after the dispatcher closes a settled Bot child Session.
func (b *Broker) RemoveClosedBotChildWorktree(ctx context.Context, r brokerstate.Record) {
	b.Maintenance.RemoveBotWorktreeNow(ctx, r)
}

// ProveWorkAutoCloseRoot checks the Root's Project checkout and any delivery
// proof that belongs to that repository. If the Session is in another
// repository, the assignment still identifies the Project checkout to audit.
func (b *Broker) ProveWorkAutoCloseRoot(ctx context.Context, a model.RootAssignment, row session.Session, commit, checkout, evidence string) string {
	g := b.Ledger.Resources.Git
	if g == nil || a.ProjectDir == "" || row.CWD == "" {
		return "work_checkout_unknown"
	}
	repo, err := g.Toplevel(ctx, a.ProjectDir)
	if err != nil {
		return "work_checkout_unknown"
	}
	projectGitDir, err := g.CommonDir(ctx, a.ProjectDir)
	if err != nil {
		return "work_checkout_unknown"
	}
	path := a.ProjectDir
	if row.CWD != path {
		liveGitDir, err := g.CommonDir(ctx, row.CWD)
		if err != nil {
			return "work_checkout_unknown"
		}
		if liveGitDir == projectGitDir {
			path = row.CWD
		}
	}
	target, code := b.workAutoCloseTarget(ctx, repo)
	if code != "" {
		return code
	}
	if code := proveTargetCheckout(ctx, g, repo, path, target, ""); code != "" {
		return code
	}
	if commit != "" {
		if checked, code := b.proveRootReportCheckout(ctx, repo, projectGitDir, target, checkout, commit); checked || code != "" {
			return code
		}
	}
	if evidence != "" {
		var outer session.DeliveryEvidence
		var receipt struct {
			Root string `json:"root"`
			Head string `json:"head"`
		}
		if json.Unmarshal([]byte(evidence), &outer) != nil || json.Unmarshal(outer.GitReceipt, &receipt) != nil {
			return "work_landing_unknown"
		}
		if checked, code := b.proveRootReportCheckout(ctx, repo, projectGitDir, target, receipt.Root, receipt.Head); checked || code != "" {
			return code
		}
	}
	if a.BotOwner.BoardItemID != "" {
		landings, err := b.Ledger.Store.Tasks.RootLandings(ctx, a.BotOwner.BoardItemID, ledger.WorkV2RootLandingLimit)
		if err != nil {
			return "work_landing_unreadable"
		}
		for _, l := range landings {
			if l.SessionID == row.ConversationID && l.Repository == repo && l.Target == target {
				return proveCommitsOnTarget(ctx, g, repo, target, l.Commit)
			}
		}
	}
	return ""
}

func (b *Broker) proveRootReportCheckout(ctx context.Context, repo, projectGitDir, target, path, commit string) (checked bool, code string) {
	if !WorkReportCommit(commit) || !filepath.IsAbs(path) {
		return false, "work_landing_unknown"
	}
	g := b.Ledger.Resources.Git
	reportGitDir, err := g.CommonDir(ctx, path)
	if err != nil {
		return false, "work_checkout_unknown"
	}
	if reportGitDir != projectGitDir {
		return false, ""
	}
	return true, proveTargetCheckout(ctx, g, repo, path, target, "", commit)
}

func WorkReportCommit(commit string) bool {
	if len(commit) != 40 && len(commit) != 64 {
		return false
	}
	_, err := hex.DecodeString(commit)
	return err == nil
}

func (b *Broker) workAutoCloseTarget(ctx context.Context, repo string) (string, string) {
	target, err := b.Maintenance.PrimaryLine(ctx, repo)
	if err != nil || target == "" {
		return "", "work_landing_unreadable"
	}
	return target, ""
}

func (b *Broker) proveCleanTargetCheckout(ctx context.Context, repo, path, target, expectedHead string, commits ...string) string {
	gotRepo, err := b.Ledger.Resources.Git.Toplevel(ctx, path)
	if err != nil || gotRepo != repo {
		return "work_checkout_unknown"
	}
	return proveTargetCheckout(ctx, b.Ledger.Resources.Git, repo, path, target, expectedHead, commits...)
}

func proveTargetCheckout(ctx context.Context, g resourcesvc.GitPort, repo, path, target, expectedHead string, commits ...string) string {
	clean, known := g.CleanForClose(ctx, path)
	if !known {
		return "work_checkout_unknown"
	}
	if !clean {
		return "work_checkout_dirty"
	}
	head, err := g.ResolveCommit(ctx, path, "HEAD")
	if err != nil || (expectedHead != "" && head != expectedHead) {
		return "work_checkout_head_changed"
	}
	return proveCommitsOnTarget(ctx, g, repo, target, append(commits, head)...)
}

func proveCommitsOnTarget(ctx context.Context, g resourcesvc.GitPort, repo, target string, commits ...string) string {
	tip, err := g.RefCommit(ctx, repo, "refs/heads/"+target)
	if err != nil || tip == "" {
		return "work_landing_unreadable"
	}
	for _, oid := range slices.Compact(commits) {
		if !WorkReportCommit(oid) {
			return "work_landing_unknown"
		}
		integrated, err := g.IsAncestor(ctx, repo, oid, tip)
		if err != nil {
			return "work_landing_unreadable"
		}
		if !integrated {
			return "work_commit_not_on_target"
		}
	}
	return ""
}

// WorkAutoCloseReviewReady identifies a report that can be checked for
// integration (or clean read-only completion) and review settlement without
// taking its terminal away.
func WorkAutoCloseReviewReady(r brokerstate.Record) bool {
	if !r.BotWorker() || (r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose) ||
		!r.AwaitingDispatcher() || r.AssistantReview.Pending != "" || r.AssistantReview.DeliveryUnknown ||
		r.Result.Status != "success" || !session.ReportCloseAllowsCheck(r.Result.CloseDecision()) || r.Worktree == nil {
		return false
	}
	if r.Worktree.Head != "" && r.Worktree.Head != r.Worktree.Base {
		return true
	}
	declared, known := r.DeclaredWrites()
	return known && len(declared) == 0 && r.Worktree.Base != ""
}

// SettleIntegratedWorkReview ends the review round after the host proves
// that its review turn ended and Git proves the reported branch has landed
// (or a read-only child wrote nothing and stays cleanly at its base commit).
// The ordinary terminal settlement and landing detector still own the
// durable task result and landing receipt.
func (b *Broker) SettleIntegratedWorkReview(ctx context.Context, r brokerstate.Record) string {
	if b.Ledger.Resources.Git == nil || !WorkAutoCloseReviewReady(r) {
		return "work_review_pending"
	}
	w := r.Worktree
	expectedHead := w.Head
	if expectedHead == "" {
		expectedHead = w.Base
	}
	carriesCommits := w.Base != "" && expectedHead != w.Base
	branchDeleted, code := b.proveChildBranch(ctx, w, expectedHead)
	if code != "" {
		return code
	}
	target, code := b.workAutoCloseTarget(ctx, w.Repository)
	if code != "" {
		return code
	}
	if carriesCommits {
		code = b.proveChildCheckoutOrRemoved(ctx, w.Repository, w.Path, target, expectedHead)
	} else {
		// Read-only children need their checkout present and clean before
		// nothing_to_land is durably recorded.
		code = b.proveCleanTargetCheckout(ctx, w.Repository, w.Path, target, expectedHead)
	}
	if code != "" {
		return code
	}
	out, ids, err := b.Dispatch.SettleGuarded(ctx, r.ID, model.StateSuccess, "", nil, func(current *brokerstate.Record) error {
		if !WorkAutoCloseReviewReady(*current) || r.AssistantReview.Round != current.AssistantReview.Round ||
			r.Worktree.Head != current.Worktree.Head || r.ChildConversationID != current.ChildConversationID ||
			r.ChildTerminalID != current.ChildTerminalID {
			return botsvc.ErrReviewChanged
		}
		current.AssistantReview.EndReason = botsvc.ReviewClosed
		return nil
	})
	if err != nil {
		beatsvc.LogWorkerPreservationFailure(r.ID, err)
		return "work_review_changed"
	}
	b.RunRecorded(ctx, ids)
	// Record landing for two cases DetectLandingsFor intentionally skips:
	// (1) a read-only / no-change child (empty branch), and
	// (2) a landed child whose delivery branch was already cleaned up after
	// its reported commit was merged onto the target.
	if out.Landing != nil && out.Landing.State == model.LandingPending {
		if !carriesCommits && b.Maintenance.NothingToLandRefusal(ctx, out) == "" {
			if _, lerr := b.Maintenance.ApplyLanding(ctx, out.ID, brokerstate.LandingRequest{
				State:   string(model.LandingNothingToLand),
				Note:    "automatic review settlement without repository changes",
				Machine: true,
			}); lerr == nil {
				return ""
			}
		}
		if carriesCommits && branchDeleted {
			if _, lerr := b.Maintenance.ApplyLanding(ctx, out.ID, brokerstate.LandingRequest{
				State:   string(model.LandingLanded),
				Target:  target,
				Commit:  expectedHead,
				Note:    "recorded by the broker: the reported delivery commit is already on the target after the branch was removed",
				Machine: true,
			}); lerr == nil {
				return ""
			}
		}
		b.Maintenance.DetectLandingsFor(ctx, []string{out.ID})
	}
	return ""
}
