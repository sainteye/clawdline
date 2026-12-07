package beatsvc

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// LandingProof is the durable Git evidence behind landed or incorporated.
type LandingProof struct {
	Commit       string
	Repo         string
	TargetCommit string
	DeliveryHead string
	Base         string
}

// DeliveryHead asks git what an isolated task's branch names now.
func (b *Maintenance) DeliveryHead(ctx context.Context, w *brokerstate.Worktree) brokerstate.BranchHead {
	out := brokerstate.BranchHead{Branch: w.Branch, Asked: true}
	exists, known := b.tasks.Resources.Git.BranchExists(ctx, w.Repository, w.Branch)
	if !known {
		return out
	}
	if !exists {
		out.Known = true
		return out
	}
	commit, err := b.tasks.Resources.Git.ResolveCommit(ctx, w.Repository, "refs/heads/"+w.Branch)
	if err != nil {
		return out
	}
	out.Commit, out.Known = commit, true
	return out
}

// Settlement is what a task is settled with: the delivery head, and what the
// branch carried past its base when it was read. Both are asked of git before
// the settling write takes the write right (D08), and only for a live
// isolated task, since a terminal one is not settled again. The count is how
// many commits the branch carried past its base, 0 unless it carried any.
func (b *Maintenance) Settlement(ctx context.Context, r brokerstate.Record) (brokerstate.BranchHead, brokerstate.LandingSettlement, int) {
	if r.Worktree == nil || r.Worktree.Detached || r.State.Terminal() {
		return brokerstate.BranchHead{}, "", 0
	}
	settled, commits := b.branchSettlement(ctx, r.Worktree)
	return b.DeliveryHead(ctx, r.Worktree), settled, commits
}

// branchSettlement asks git what a delivery branch carries past the commit it
// was cut from. It is the same question `proveDelivery` asks a branch hours
// later, put at the one moment the answer can still be acted on.
func (b *Maintenance) branchSettlement(ctx context.Context, w *brokerstate.Worktree) (brokerstate.LandingSettlement, int) {
	commits, known := b.tasks.Resources.Git.Commits(ctx, w.Repository, w.Base, w.Branch)
	switch {
	case !known:
		return brokerstate.SettlementUnreadable, 0
	case commits == 0:
		return brokerstate.SettlementEmpty, 0
	}
	return brokerstate.SettlementCarried, commits
}

// Unverifiable reports whether a pending landing is one this ledger cannot
// check. A landing is proved by asking git whether the delivery is on the
// branch the record names as its target, so a record that names no target has
// nothing to ask about: the row is owed, and whether the work is already on
// master is a question nobody here can put. A delivery branch git could not
// count when the task ended is the same kind of nothing.
//
// It is not "the work has not landed". That is the sentence this ledger has
// been saying about such rows, and it is the one thing the reading does not
// show. Everything that draws a pending landing reads this to choose between
// "owed" and "owed, and nobody can say whether it still is".
func Unverifiable(l *brokerstate.Landing) bool {
	if l == nil || l.State != brokerstate.LandingPending {
		return false
	}
	return l.Target == "" || l.Settlement == brokerstate.SettlementUnreadable
}

// DeliveryEvidence is the sentence that says what a task's own checkout shows
// it wrote. Empty means it shows it wrote nothing, and that is the one answer
// `nothing_to_land` may rest on.
//
// **Two facts, asked of two different things.** What the branch carries is
// asked of the repository, which is still there; what the checkout holds
// uncommitted is asked of a directory the sweep takes within the day. So one
// of them is routinely unknown while the other is known exactly, and a
// sentence that reports either unknown as "no commit count" sends a reader to
// look at something that has no problem. Measured on 2026-09-20: nineteen
// unlanded rows all read "this machine has no commit count for its checkout",
// while every one of their branches was still there and every count was
// known — what was missing was the worktree (work-system-review §3.2, G2).
//
// A positive answer from either fact beats an unknown from the other: a branch
// that carries three commits has something to land whether or not its checkout
// can be read.
func DeliveryEvidence(commits int, commitsKnown, dirty, dirtyKnown bool, kept string) string {
	if commitsKnown && commits > 0 {
		return "its branch carries " + strconv.Itoa(commits) + " commit(s)"
	}
	if dirtyKnown && dirty {
		if kept != "" {
			return "its checkout had uncommitted changes, kept on the branch " + kept + " when it was reclaimed"
		}
		return "its checkout has uncommitted changes"
	}
	if !commitsKnown {
		return "this machine could not count what its delivery branch carries, and an unknown count is not permission"
	}
	if !dirtyKnown {
		return "its branch carries nothing past its base, and this machine could not read its checkout to say " +
			"whether anything is uncommitted there"
	}
	return ""
}

// Unverified is the refusal every failed proof gives. The code is the one a
// caller already matches on (cutover A5); `reason` says which step refused,
// because "not on the target" and "that commit was there before this task"
// send a person to different places.
func Unverified(reason, message string) brokerstate.Refusal {
	return brokerstate.RefuseWith(http.StatusConflict, "unverified_landing", message, map[string]any{"reason": reason})
}

func UnverifiedRaw(reason, message string) brokerstate.Refusal {
	return brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing", message, map[string]any{"reason": reason})
}

// The reasons a landing is not proved.
const (
	UnverifiedCommit     = "commit_unresolved"
	UnverifiedTarget     = "target_unresolved"
	UnverifiedNotOn      = "not_on_target"
	UnverifiedBase       = "base_unknown"
	UnverifiedPredates   = "predates_dispatch"
	UnverifiedDelivery   = "delivery_unknown"
	UnverifiedNothing    = "nothing_delivered"
	UnverifiedNotCarried = "not_the_delivery"
	UnverifiedReverted   = "delivery_reverted"

	UnverifiedCarrierRequired = "carrier_required"
	UnverifiedCarrierSelf     = "carrier_is_delivery"
	UnverifiedCarrierMissing  = "carrier_unresolved"
	UnverifiedCarrierLanded   = "carrier_not_landed"
	UnverifiedCarrierRepo     = "carrier_repository_mismatch"
	UnverifiedCarrierTarget   = "carrier_target_mismatch"
	UnverifiedCarrierCommit   = "carrier_commit_mismatch"
	UnverifiedAlreadyCarried  = "delivery_is_ancestor"
)

// ProveDelivery proves a landed commit is this task's work on the target, or
// says which step it failed. head is the delivery branch as the proof read it,
// for the landing write to record (G17).
//
// Every git answer that cannot be had refuses: an unknown is not a proof.
func (b *Maintenance) ProveDelivery(ctx context.Context, r brokerstate.Record, commit, target string) (LandingProof, brokerstate.BranchHead, error) {
	repo := r.Repository
	if r.Worktree != nil && r.Worktree.Repository != "" {
		repo = r.Worktree.Repository
	}
	if repo == "" || !b.tasks.Resources.Git.ValidBranchName(ctx, target) {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedTarget,
			"The target must be a local branch of the task's repository.")
	}
	c, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, commit)
	if err != nil {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCommit,
			"The commit does not resolve in the task's repository.")
	}
	t, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, "refs/heads/"+target)
	if err != nil {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedTarget,
			"The target branch does not resolve in the task's repository.")
	}
	if on, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, c, t); err != nil || !on {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedNotOn,
			"The commit must resolve in the task repository and be contained by the named local target branch.")
	}

	base := r.DispatchBase
	if r.Worktree != nil {
		base = r.Worktree.Base
	}
	if base == "" {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedBase,
			"This task has no recorded base — it was stored before the broker kept one, or its repository "+
				"could not be read when it was dispatched — so nothing tells its work apart from what was "+
				"already there. It cannot be proved landed; record it abandoned, or nothing_to_land.")
	}
	// The base itself, or anything under it, was in the repository before this
	// task was admitted, and landing it proves nothing about this task (D51).
	if under, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, c, base); err != nil || under {
		return LandingProof{}, brokerstate.BranchHead{}, brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing",
			"That commit was already in the repository when this task was dispatched (base "+brokerstate.ShortCommit(base)+
				"), so it is not this task's work. Name the commit that carries the delivery onto the target.",
			map[string]any{"reason": UnverifiedPredates, "base": base})
	}
	proof := LandingProof{Commit: c, Repo: repo, TargetCommit: t, Base: base}
	if r.Worktree == nil {
		return proof, brokerstate.BranchHead{}, nil
	}

	// The delivery is the branch: what it holds now if git can say, and
	// otherwise what it held when the task settled. A root that commits a
	// child's work onto the branch after it settled has added to the
	// delivery, and the proof follows the branch, not the moment.
	head := b.DeliveryHead(ctx, r.Worktree)
	h := head.Commit
	if h == "" {
		h = r.Worktree.Head
	}
	if h == "" {
		return LandingProof{}, head, UnverifiedRaw(UnverifiedDelivery,
			"The delivery branch "+r.Worktree.Branch+" could not be read and no head was recorded when the "+
				"task settled, so there is no delivery to prove.")
	}
	if under, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, h, base); err != nil || under {
		return LandingProof{}, head, brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing",
			"The delivery branch "+r.Worktree.Branch+" carries nothing past its base "+brokerstate.ShortCommit(base)+
				"; there is no delivery to land. If this task wrote nothing, record nothing_to_land.",
			map[string]any{"reason": UnverifiedNothing, "base": base, "delivery_head": h})
	}
	if carried, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, h, c); err != nil || !carried {
		return LandingProof{}, head, brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing",
			"The commit does not carry this task's delivery head "+brokerstate.ShortCommit(h)+
				"; name the commit on the target that contains the delivery branch.",
			map[string]any{"reason": UnverifiedNotCarried, "delivery_head": h})
	}
	if refused := b.revertedRefusal(ctx, repo, base, h, c, t); refused != nil {
		return LandingProof{}, head, refused
	}
	proof.DeliveryHead = h
	return proof, head, nil
}

// revertedRefusal refuses a delivery the named commit's tree, or the target as
// it stands, shows backed out: merged and then reverted. Ancestry cannot tell,
// because every commit after the merge, the revert included, descends from
// it; on 2026-11-25 four deliveries read landed on the very commit that
// reverted them, and a fifth incorporated on it because git cherry still
// found its patches upstream of the revert. Neither the revert's message nor
// patch-ids are asked: the trees are, path by path (git.DeliveryPresence).
//
// Refused only when no path still carries the delivery and at least one is
// back where it started, so a partial revert, or a delivery whose every line
// was later rewritten, is not caught here; a git that cannot answer is an
// unknown, which refuses like every other unknown in a proof.
func (b *Maintenance) revertedRefusal(ctx context.Context, repo, base, head, commit, target string) error {
	trees := []string{commit}
	if target != "" && target != commit {
		trees = append(trees, target)
	}
	for _, at := range trees {
		p, err := b.tasks.Resources.Git.DeliveryPresence(ctx, repo, base, head, at)
		if err != nil {
			return brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing",
				"Git could not compare the delivery "+brokerstate.ShortCommit(head)+" with the tree of "+brokerstate.ShortCommit(at)+
					", so it cannot be shown to still be there.",
				map[string]any{"reason": UnverifiedDelivery, "delivery_head": head})
		}
		if p.Gone() {
			return brokerstate.RefuseRawWith(http.StatusConflict, "unverified_landing", fmt.Sprintf(
				"The tree of %s no longer carries the delivery %s: %d of the paths it changed are back as they "+
					"were before it and none still holds its change. It was reverted after it reached the "+
					"target; a reverted delivery stays pending until it lands again.",
				brokerstate.ShortCommit(at), brokerstate.ShortCommit(head), p.Reverted),
				map[string]any{"reason": UnverifiedReverted, "delivery_head": head, "tree": at,
					"paths_reverted": p.Reverted, "paths_unknown": p.Unknown})
		}
	}
	return nil
}

// proveIncorporated proves the part of a semantic integration the ledger can
// prove without pretending Git understands program meaning:
//
//   - this task has a non-empty, resolvable delivery that is not itself an
//     ancestor of the named commit (otherwise ordinary `landed` is the word);
//   - another task in the same repository has a broker-verified
//     `landed` record for this exact target and commit.
//
// The link, repository, target and commits are facts. Whether a conflict
// resolution preserves every intended behaviour of the first delivery is a
// review judgement and remains in Landing.Note; comparing trees cannot prove
// it when the point of the integration was to rewrite conflicting changes.
func (b *Maintenance) proveIncorporated(ctx context.Context, r brokerstate.Record, carrierID, commit, target string) (LandingProof, brokerstate.BranchHead, error) {
	if carrierID == "" {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierRequired,
			"incorporated must name the other task whose verified landing carried this delivery.")
	}
	if !brokerstate.IsTaskID(carrierID) {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierMissing,
			"carrier_task must be a lowercase task UUID recorded by this broker.")
	}
	if carrierID == r.ID {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierSelf,
			"A delivery cannot be its own integration carrier; use landed when its own commit reached the target.")
	}
	carrier, _, err := b.tasks.Record(ctx, carrierID)
	if err != nil {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierMissing,
			"The named carrier task is not a readable record in this broker.")
	}
	if carrier.Landing == nil || carrier.Landing.State != brokerstate.LandingLanded || carrier.Landing.Commit == "" {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierLanded,
			"The named carrier task has no broker-verified landed commit.")
	}

	repo := LandingRepository(r)
	carrierRepo := LandingRepository(carrier)
	if repo == "" || carrierRepo == "" || filepath.Clean(repo) != filepath.Clean(carrierRepo) {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierRepo,
			"The delivery and its carrier must belong to the same repository.")
	}
	if carrier.Landing.Target != target {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierTarget,
			"The carrier task's verified landing names another target.")
	}
	c, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, commit)
	if err != nil || c != carrier.Landing.Commit {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedCarrierCommit,
			"The commit must be the exact commit in the carrier task's verified landing.")
	}

	if r.Worktree == nil || r.Worktree.Base == "" {
		return LandingProof{}, brokerstate.BranchHead{}, Unverified(UnverifiedDelivery,
			"This task has no isolated delivery head and base to distinguish from the carrier's work.")
	}
	head := b.DeliveryHead(ctx, r.Worktree)
	h := head.Commit
	if h == "" {
		h = r.Worktree.Head
	}
	if h == "" {
		return LandingProof{}, head, Unverified(UnverifiedDelivery,
			"The original delivery branch is gone and no delivery head was recorded when the task settled.")
	}
	resolvedHead, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, h)
	if err != nil {
		return LandingProof{}, head, Unverified(UnverifiedDelivery,
			"The original delivery head no longer resolves in the task's repository.")
	}
	base, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, r.Worktree.Base)
	if err != nil {
		return LandingProof{}, head, Unverified(UnverifiedBase,
			"The original delivery's recorded base no longer resolves in the task's repository.")
	}
	if under, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, resolvedHead, base); err != nil || under {
		return LandingProof{}, head, Unverified(UnverifiedNothing,
			"The original delivery carries nothing past its recorded base.")
	}
	if carried, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, resolvedHead, c); err != nil {
		return LandingProof{}, head, Unverified(UnverifiedDelivery,
			"Git could not compare the original delivery with the carrier commit.")
	} else if carried {
		return LandingProof{}, head, Unverified(UnverifiedAlreadyCarried,
			"The carrier commit already contains the delivery commit by ancestry; record it as landed instead.")
	}
	// The original delivery's own paths are not asked of the trees: an
	// integration may rewrite them, which is the point of incorporated. What
	// is asked is that the carrier's landing still stands — that the target
	// has not since backed the carrier's own delivery out — since that
	// landing is the whole of the evidence here.
	if carrier.Landing.DeliveryHead != "" && carrier.Landing.Base != "" {
		targetNow, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, "refs/heads/"+target)
		if err != nil {
			return LandingProof{}, head, Unverified(UnverifiedTarget,
				"The target branch does not resolve in the task's repository.")
		}
		if refused := b.revertedRefusal(ctx, repo, carrier.Landing.Base, carrier.Landing.DeliveryHead, c,
			targetNow); refused != nil {
			return LandingProof{}, head, refused
		}
	}
	return LandingProof{Commit: c, Repo: repo, TargetCommit: carrier.Landing.TargetCommit,
		DeliveryHead: resolvedHead, Base: base}, head, nil
}

func LandingRepository(r brokerstate.Record) string {
	if r.Worktree != nil && r.Worktree.Repository != "" {
		return r.Worktree.Repository
	}
	return r.Repository
}

// presence is who the beat's last reading showed, kept for the one question a
// pending landing asks of it: is the session that owes it still here. It is an
// observation, held in memory and replaced by every pass (D04).
type presence struct {
	at time.Time
	// conversations is every assistant session's conversation id in the
	// reading, to its assistant.
	conversations map[string]string
	// anonymous is an assistant session in the reading whose conversation
	// could not be named. It could be anybody's, so while there is one,
	// nobody's absence is proved.
	anonymous bool
	// processes is whether the process table answered completely. Every
	// assistant runs as a process, whatever terminal it is drawn in, so this
	// is the one source whose silence about a conversation means it is not
	// running — unlike the whole reading's completeness, which an iTerm2
	// that cannot be asked keeps false on this Mac for ever (D05 ③).
	processes bool
}

// PresenceFresh is how old the last reading may be and still answer. A beat
// that has stopped has not said anybody left.
const PresenceFresh = 30 * time.Second

func presenceOf(rd brokerstate.Reading) presence {
	p := presence{at: rd.At, conversations: map[string]string{}, processes: rd.SourceComplete("ps")}
	for _, s := range rd.Sessions {
		if !s.IsAssistant() {
			continue
		}
		if s.ConversationID == "" {
			p.anonymous = true
			continue
		}
		p.conversations[s.ConversationID] = string(s.Assistant)
	}
	return p
}

// Obligation is what a pending landing means now; empty for any other.
//
// Live is positive evidence — the owning root's conversation is in the last
// reading. Orphaned is positive evidence too: the task has no root that could
// land it, or the process table answered completely, named every assistant it
// listed, and none of them is the root. Anything short of that is unknown.
func (b *Maintenance) Obligation(r brokerstate.Record) brokerstate.Obligation {
	if r.Landing == nil || r.Landing.State != brokerstate.LandingPending {
		return ""
	}
	if r.Root == nil || r.Root.SessionID == "" {
		return brokerstate.ObligationOrphaned
	}
	switch b.OwnerLiveness(r.Root.SessionID, r.Root.Assistant) {
	case work.Live:
		return brokerstate.ObligationLive
	case work.Gone:
		return brokerstate.ObligationOrphaned
	}
	return brokerstate.ObligationUnknown
}

// OwnerLiveness is where the beat's last reading places one conversation: the
// one answer to "is the session that owes this still here", read by a pending
// landing and by a to-do alike (todos.go), in the three-valued vocabulary the
// board's tracks use (internal/domain/work).
//
// Live is the conversation in a fresh reading. Gone is a fresh reading whose
// process table answered completely and named every assistant it listed,
// without it. Anything short of that — a stale reading, a partial process
// table, an assistant nobody could name — is unknown, and unknown never
// proves anybody left.
func (b *Maintenance) OwnerLiveness(conversation, assistant string) work.Liveness {
	p := b.beatService.observed.presence()
	if p.at.IsZero() || b.tasks.Now().Sub(p.at) > PresenceFresh {
		return work.Unknown
	}
	if a, ok := p.conversations[conversation]; ok && (assistant == "" || a == assistant) {
		return work.Live
	}
	if p.processes && !p.anonymous {
		return work.Gone
	}
	return work.Unknown
}
