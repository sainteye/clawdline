package resourcesvc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

const ReclaimGraceDefault = taskresource.ScratchRetentionSecondsLimit * time.Second

// The subjects a decision is about.
const (
	ReclaimWorktree = "worktree"
	ReclaimTaskDir  = "task_dir"
	// ReclaimTaskArtifacts (task_resources.go) is a settled task's
	// artifacts/, past its retention.
	// ReclaimCallbackFiles is a settled callback's evidence files (callback.go).
	ReclaimCallbackFiles = "callback_files"
)

// The outcomes. The `would_` pair is a dry run's.
const (
	ReclaimRemoved       = "removed"
	ReclaimPreserved     = "preserved_and_removed"
	ReclaimKept          = "kept"
	ReclaimWouldRemove   = "would_remove"
	ReclaimWouldPreserve = "would_preserve_and_remove"
)

// The reasons. A kept reason names the question that had no positive answer.
const (
	// removed
	WhyLanded            = "landed"              // clean, and its commit is on the recorded target
	WhyEmpty             = "empty"               // clean, and its branch has no commit over its base (D13)
	WhyCommittedOnBranch = "committed_on_branch" // clean, not landed: its commits on the delivery branch and a preservation branch
	WhyPreserved         = "preserved"           // edits kept on a preservation branch and a proved patch
	WhyWorkScratch       = "work_scratch"        // a task directory's work/, which the briefing declares disposable
	WhyCallbackFiles     = "callback_files"      // a callback settled over CallbackRetentionDays ago: its output, pid, exit, attempt and lock files
	// kept
	WhyLive              = "task_live"
	WhyGrace             = "within_grace"
	WhyOwnerPresent      = "owner_present"
	WhyOwnerUnknown      = "owner_unknown"
	WhyPathNotOwned      = "path_not_owned"
	WhyUnreadable        = "unreadable"
	WhyNested            = "nested_repository"
	WhyFiltered          = "filters_present"
	WhyPreserveFail      = "preserve_failed"
	WhyChanged           = "changed_during_sweep"
	WhyOutputsUnverified = "outputs_unverified"
	WhyUnrecorded        = "intent_not_recorded"
	WhyRemoveFailed      = "remove_failed"
	WhyReclaimDeadline   = "reclaim_deadline_exceeded"
)

// The outcome recorded before a removal is attempted, so a removal that a
// crash interrupts still has its row (#46, and D08's intent-first rule).
const ReclaimRemoving = "removing"

// ReclaimDecision is what the sweep decided about one subject, and what it
// rested the decision on.
type ReclaimDecision struct {
	Task     string         `json:"task"`
	Subject  string         `json:"subject"`
	Path     string         `json:"path"`
	Outcome  string         `json:"outcome"`
	Reason   string         `json:"reason"`
	Bytes    int64          `json:"bytes"`
	Evidence map[string]any `json:"evidence,omitempty"`
}

// ReclaimReport is one sweep.
type ReclaimReport struct {
	At        time.Time         `json:"at"`
	DryRun    bool              `json:"dry_run"`
	Grace     time.Duration     `json:"-"`
	Decisions []ReclaimDecision `json:"decisions"`
	Foreign   []string          `json:"foreign"`
	// ForeignCount is every foreign entry, of which Foreign names at most
	// the report’s sample limit.
	ForeignCount int   `json:"foreign_count"`
	Removed      int   `json:"removed"`
	Preserved    int   `json:"preserved"`
	Kept         int   `json:"kept"`
	BytesFreed   int64 `json:"bytes_freed"`
	// Deferred counts candidate tasks left unchecked by the limit or deadline.
	Deferred int `json:"deferred"`
	// Unreadable is how many stored rows could not be decoded; their files
	// are not touched, because nothing about them can be proved.
	Unreadable int `json:"unreadable"`
}

// OwnedPath is whether path is exactly where this broker would have put the
// named subject: under root as spelled, under root as resolved, and named for
// the task. The first check is on the spelling, before any other spelling of
// it is consulted (the dispatch policy's rule for anything that deletes).
func OwnedPath(root, path, taskID string) bool {
	if root == "" || path == "" || !filepath.IsAbs(path) {
		return false
	}
	root, path = filepath.Clean(root), filepath.Clean(path)
	if !strings.HasPrefix(path, root+string(filepath.Separator)) || filepath.Base(path) != taskID {
		return false
	}
	resolvedRoot, err1 := filepath.EvalSymlinks(root)
	resolved, err2 := filepath.EvalSymlinks(path)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.HasPrefix(resolved, resolvedRoot+string(filepath.Separator)) && filepath.Base(resolved) == taskID
}

// RemoveOwned removes path only after proving, again and as spelled, that it
// is `root/<name>`, delegating to root-confined bottom-up removal inside os.Root
// that never follows symlinks or chmods symlink targets.
func RemoveOwned(ctx context.Context, p ResourceFSPort, root, path, name, expectedDigest string) error {
	if !OwnedPath(root, path, name) {
		return errors.New("refusing to remove a path this broker cannot prove it owns: " + path)
	}
	return p.RemoveReviewedLegacyScratch(ctx, root, name, expectedDigest)
}

func (s *Service) Grace() time.Duration {
	if s.ReclaimGrace > 0 {
		return s.ReclaimGrace
	}
	if s.ReclaimGrace < 0 {
		return 0
	}
	return ReclaimGraceDefault
}

func MarkReclaim(ctx context.Context, store interface {
	MarkReclaim(context.Context, ledger.Reclaim, *ledger.Event) (bool, error)
}, d ReclaimDecision, at time.Time) error {
	detail, _ := json.Marshal(d.Evidence)
	payload, _ := json.Marshal(d)
	_, err := store.MarkReclaim(ctx, ledger.Reclaim{
		Task: d.Task, Subject: d.Subject, Outcome: d.Outcome, Reason: d.Reason, Bytes: d.Bytes,
		Detail: detail, LastAt: at,
	}, &ledger.Event{Kind: "reclaim." + d.Subject + "." + d.Outcome, Subject: d.Task, Payload: payload})
	return err
}

func kept(r Task, subject, path, why string, evidence map[string]any) ReclaimDecision {
	return ReclaimDecision{Task: r.ID, Subject: subject, Path: path, Outcome: ReclaimKept, Reason: why, Evidence: evidence}
}

func ProcessTableReclaimReason(err error) string {
	var failure taskresources.Failure
	if errors.As(err, &failure) && taskresource.IsProcessTableFailure(failure.Code) {
		return failure.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return WhyReclaimDeadline
	}
	return WhyOwnerUnknown
}

// OwnerGone first proves tab absence, then proves no process uses the paths.
func OwnerGone(tabs TabEvidence, r Task, occupied func(...string) (string, error), paths ...string) (bool, string, map[string]any) {
	if tabs == nil {
		return false, WhyOwnerUnknown, nil
	}
	answer, why, evidence := tabs(r)
	if why != "" {
		return false, why, evidence
	}
	evidence["tab"] = answer
	inside, err := occupied(paths...)
	if err != nil {
		evidence["process_table"] = err.Error()
		return false, ProcessTableReclaimReason(err), evidence
	}
	if inside != "" {
		evidence["working_inside"] = inside
		return false, WhyOwnerPresent, evidence
	}
	evidence["process_table"] = "no process works inside"
	return true, "", evidence
}
