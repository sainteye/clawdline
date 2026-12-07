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

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func workAutoCloseChildSettledLanding(r Record) bool {
	if r.Landing == nil {
		return false
	}
	switch r.Landing.State {
	case LandingLanded:
		return r.Landing.Target != ""
	case LandingNothingToLand:
		return true
	default:
		return false
	}
}

// WorkAutoCloseReadOnlyReady reports whether a Bot child with auto_close
// enabled declared no writes, produced no commits past its base, and reported
// success with close.decision="ready" while awaiting dispatcher review.
// Such a task is NOT blocked: it auto-closes once the dispatcher review turn
// completes (or after the idle grace when review is off).
func WorkAutoCloseReadOnlyReady(r Record) bool {
	if !r.botWorker() || (r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose) ||
		!r.awaitingDispatcher() || r.AssistantReview.Pending != "" || r.AssistantReview.DeliveryUnknown ||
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
func WorkAutoCloseChildBlocker(r Record) string {
	if r.Result == nil || !session.ReportCloseAllowsCheck(r.Result.CloseDecision()) {
		return ""
	}
	switch {
	case r.AssistantOwner != nil && r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose:
		return "work_auto_close_disabled"
	case r.Result.Status != "success":
		return "work_report_unsuccessful"
	case r.awaitingDispatcher() || !r.workCloseReviewSettled():
		if WorkAutoCloseReadOnlyReady(r) {
			return ""
		}
		return "work_report_dispatcher_pending"
	case !workAutoCloseChildSettledLanding(r):
		return "work_landing_pending"
	default:
		return ""
	}
}

func WorkAutoCloseChildReady(r Record) bool {
	return r.botWorker() && (r.ChildCloseScheduled() || (r.AssistantOwner.AutoClose == nil || *r.AssistantOwner.AutoClose) &&
		r.Result != nil && session.ReportCloseAllowsCheck(r.Result.CloseDecision())) && r.childCloseSettled()
}

func (r Record) childCloseSettled() bool {
	return r.State == StateSuccess && r.Result != nil && r.Result.Status == "success" &&
		r.workCloseReviewSettled() && workAutoCloseChildSettledLanding(r) && !r.Landing.At.IsZero()
}

func (r Record) WorkCloseReportAt() time.Time {
	if !r.CloseAmendedAt.IsZero() {
		return r.CloseAmendedAt
	}
	if r.AssistantReview != nil && !r.AssistantReview.ReportedAt.IsZero() {
		return r.AssistantReview.ReportedAt
	}
	return r.FinishedAt
}

func (r Record) ChildCloseScheduled() bool {
	return !r.CloseRequestedFor.IsZero() && r.CloseRequestedFor.Equal(r.WorkCloseReportAt())
}

func (b *Broker) RequestBotChildClose(ctx context.Context, expected Record) error {
	_, err := b.mutate(ctx, expected.ID, "task.close_requested", func(r *Record) error {
		if !r.botWorker() || !r.childCloseSettled() || r.ChildTerminalID != expected.ChildTerminalID ||
			r.ChildConversationID != expected.ChildConversationID || !r.WorkCloseReportAt().Equal(expected.WorkCloseReportAt()) ||
			r.ReportedInputRevision != r.WorkInputRevision {
			return assistantFailure(pa.ContextStale, "work_report_changed_or_in_grace")
		}
		if r.ChildCloseScheduled() {
			return errUnchanged
		}
		r.CloseRequestedFor = expected.WorkCloseReportAt()
		return nil
	})
	return err
}

func (b *Broker) ClearBotChildClose(ctx context.Context, id string, reportAt time.Time) error {
	_, err := b.mutate(ctx, id, "task.close_request_settled", func(r *Record) error {
		if !r.CloseRequestedFor.Equal(reportAt) {
			return errUnchanged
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
func (b *Broker) ProveWorkAutoCloseChild(ctx context.Context, r Record) string {
	w, landing := r.Worktree, r.Landing
	if b.Resources.Git == nil || w == nil || landing == nil || w.Repository == "" || w.Path == "" {
		return "work_landing_unknown"
	}
	if landing.State == LandingNothingToLand {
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
	if landing.State != LandingLanded {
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

func (b *Broker) proveChildBranch(ctx context.Context, w *Worktree, expectedHead string) (deleted bool, code string) {
	head := b.deliveryHead(ctx, w)
	if !head.known {
		return false, "work_branch_unreadable"
	}
	if head.commit == "" {
		return true, ""
	}
	if head.commit != expectedHead {
		return false, "work_branch_moved"
	}
	return false, ""
}

func (b *Broker) proveChildCheckoutOrRemoved(ctx context.Context, repo, path, target, expectedHead string, commits ...string) string {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return b.proveCommitsOnTarget(ctx, repo, target, append(commits, expectedHead)...)
	} else if err != nil {
		return "work_checkout_unknown"
	}
	return b.proveCleanTargetCheckout(ctx, repo, path, target, expectedHead, commits...)
}

// applySettledWorktreeHead keeps an authenticated Bot review round's reported
// delivery commit past Base when its branch was cleaned up before settlement,
// so proveDelivery can still verify it on the target branch.
func applySettledWorktreeHead(r *Record, commit string) {
	if commit == "" && r.AssistantReview != nil &&
		r.Worktree.Head != "" && r.Worktree.Head != r.Worktree.Base {
		return
	}
	r.Worktree.Head = commit
}

// ProveWorkAutoCloseRoot accepts a named report checkout or the checkout in
// structured delivery evidence. An exact Board landing is another receipt
// when the assignment and conversation both identify it. When a Root reports
// ready without naming landed commits (for example read-only investigation or
// deduplication), a clean checkout whose HEAD is already on the target branch
// proves no unlanded local work remains in that checkout.
func (b *Broker) ProveWorkAutoCloseRoot(ctx context.Context, a RootAssignment, row session.Session, commit, checkout, evidence string) string {
	if b.Resources.Git == nil || a.ProjectDir == "" || row.CWD == "" {
		return "work_checkout_unknown"
	}
	repo, err := b.Resources.Git.Toplevel(ctx, a.ProjectDir)
	if err != nil {
		return "work_checkout_unknown"
	}
	target, code := b.workAutoCloseTarget(ctx, repo)
	if code != "" {
		return code
	}
	if code := b.proveCleanTargetCheckout(ctx, repo, row.CWD, target, ""); code != "" {
		return code
	}
	if commit != "" {
		if !WorkReportCommit(commit) || !filepath.IsAbs(checkout) {
			return "work_landing_unknown"
		}
		return b.proveCleanTargetCheckout(ctx, repo, checkout, target, "", commit)
	}
	if evidence != "" {
		var outer session.DeliveryEvidence
		var receipt struct {
			Root string `json:"root"`
			Head string `json:"head"`
		}
		if json.Unmarshal([]byte(evidence), &outer) != nil || json.Unmarshal(outer.GitReceipt, &receipt) != nil ||
			!filepath.IsAbs(receipt.Root) || !WorkReportCommit(receipt.Head) {
			return "work_landing_unknown"
		}
		return b.proveCleanTargetCheckout(ctx, repo, receipt.Root, target, "", receipt.Head)
	}
	if a.BotOwner.BoardItemID != "" {
		landings, err := b.Store.RootLandings(ctx, a.BotOwner.BoardItemID, ledger.WorkV2RootLandingLimit)
		if err != nil {
			return "work_landing_unreadable"
		}
		for _, l := range landings {
			if l.SessionID == row.ConversationID && l.Repository == repo && l.Target == target {
				return b.proveCleanTargetCheckout(ctx, repo, row.CWD, target, "", l.Commit)
			}
		}
	}
	return ""
}

func WorkReportCommit(commit string) bool {
	if len(commit) != 40 && len(commit) != 64 {
		return false
	}
	_, err := hex.DecodeString(commit)
	return err == nil
}

func (b *Broker) workAutoCloseTarget(ctx context.Context, repo string) (string, string) {
	target, err := b.primaryLine(ctx, repo)
	if err != nil || target == "" {
		return "", "work_landing_unreadable"
	}
	return target, ""
}

func (b *Broker) proveCleanTargetCheckout(ctx context.Context, repo, path, target, expectedHead string, commits ...string) string {
	gotRepo, err := b.Resources.Git.Toplevel(ctx, path)
	if err != nil || gotRepo != repo {
		return "work_checkout_unknown"
	}
	clean, known := b.Resources.Git.CleanForClose(ctx, path)
	if !known {
		return "work_checkout_unknown"
	}
	if !clean {
		return "work_checkout_dirty"
	}
	head, err := b.Resources.Git.ResolveCommit(ctx, path, "HEAD")
	if err != nil || (expectedHead != "" && head != expectedHead) {
		return "work_checkout_head_changed"
	}
	return b.proveCommitsOnTarget(ctx, repo, target, append(commits, head)...)
}

func (b *Broker) proveCommitsOnTarget(ctx context.Context, repo, target string, commits ...string) string {
	tip, err := b.Resources.Git.RefCommit(ctx, repo, "refs/heads/"+target)
	if err != nil || tip == "" {
		return "work_landing_unreadable"
	}
	for _, oid := range slices.Compact(commits) {
		if !WorkReportCommit(oid) {
			return "work_landing_unknown"
		}
		integrated, err := b.Resources.Git.IsAncestor(ctx, repo, oid, tip)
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
func WorkAutoCloseReviewReady(r Record) bool {
	if !r.botWorker() || (r.AssistantOwner.AutoClose != nil && !*r.AssistantOwner.AutoClose) ||
		!r.awaitingDispatcher() || r.AssistantReview.Pending != "" || r.AssistantReview.DeliveryUnknown ||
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
func (b *Broker) SettleIntegratedWorkReview(ctx context.Context, r Record) string {
	if b.Resources.Git == nil || !WorkAutoCloseReviewReady(r) {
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
	out, ids, err := b.settleGuarded(ctx, r.ID, StateSuccess, "", nil, func(current *Record) error {
		if !WorkAutoCloseReviewReady(*current) || r.AssistantReview.Round != current.AssistantReview.Round ||
			r.Worktree.Head != current.Worktree.Head || r.ChildConversationID != current.ChildConversationID ||
			r.ChildTerminalID != current.ChildTerminalID {
			return errAssistantReviewChanged
		}
		current.AssistantReview.EndReason = assistantReviewClosed
		return nil
	})
	if err != nil {
		logWorkerPreservationFailure(r.ID, err)
		return "work_review_changed"
	}
	b.runRecorded(ctx, ids)
	// Record landing for two cases DetectLandingsFor intentionally skips:
	// (1) a read-only / no-change child (empty branch), and
	// (2) a landed child whose delivery branch was already cleaned up after
	// its reported commit was merged onto the target.
	if out.Landing != nil && out.Landing.State == LandingPending {
		if !carriesCommits && b.nothingToLandRefusal(ctx, out) == "" {
			if _, lerr := b.land(ctx, out.ID, LandingRequest{
				State:   string(LandingNothingToLand),
				Note:    "automatic review settlement without repository changes",
				Machine: true,
			}); lerr == nil {
				return ""
			}
		}
		if carriesCommits && branchDeleted {
			if _, lerr := b.land(ctx, out.ID, LandingRequest{
				State:   string(LandingLanded),
				Target:  target,
				Commit:  expectedHead,
				Note:    "recorded by the broker: the reported delivery commit is already on the target after the branch was removed",
				Machine: true,
			}); lerr == nil {
				return ""
			}
		}
		b.DetectLandingsFor(ctx, []string{out.ID})
	}
	return ""
}
