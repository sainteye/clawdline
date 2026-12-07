package beatsvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/repository"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// Defaults. The grace is limits §4.2's `work` row: twenty-four hours after
// the task ended, and never while its owner may still be there.
const (
	// reclaimEvery is how often the beat starts a sweep, and reclaimFirst how
	// long after the broker starts it runs its first — late enough that the
	// first reading of the machine is in (the Swift app's six hours and its
	// sweep at start, `Orchestrator.swift:6437`).
	reclaimEvery = 6 * time.Hour
	reclaimFirst = 2 * time.Minute
	// reclaimDeadline bounds one automatic sweep: past it, the rest wait for
	// the next. A removal already begun is never cut short by it.
	ReclaimDeadline = 30 * time.Minute
	// removeTimeout bounds one `git worktree remove`, on a context no caller
	// can cancel, so a request that gives up does not kill a removal halfway.
	removeTimeout = 2 * time.Minute
	// reclaimSweepLimit is how many subjects one sweep asks git about. The
	// rest wait for the next sweep, which starts where this one stopped
	// (broker-design #29: bounded, and advancing).
	ReclaimSweepLimit = 64
	// reclaimForeignLimit is how many foreign entries one report names; the
	// count is always whole.
	reclaimForeignLimit = 64
)

// KeepReading remembers the pass's owner evidence for readers off the beat.
func (b *Maintenance) KeepReading(rd brokerstate.Reading) {
	b.tasks.Resources.Reclamation.RememberTabs(brokerstate.ResourceTabs(rd))
}

// ErrReclaimRunning is a sweep asked for while one is already running.
var ErrReclaimRunning = brokerstate.RefuseWith(409, "reclaim_running",
	"A reclamation sweep is already running; read its report when it ends.", WithRemedy(nil, "reclaim_running"))

// LastReclaim is the last sweep's report, nil before the first.
func (b *Maintenance) LastReclaim() *brokerstate.ReclaimReport {
	return b.tasks.Resources.Reclamation.LastReport()
}

// Reclaims is every standing decision, the longest-standing first.
func (b *Maintenance) Reclaims(ctx context.Context) ([]ledger.Reclaim, error) {
	rows, err := b.tasks.Store.Reclaims(ctx)
	if err != nil {
		return nil, brokerstate.StoreError(err)
	}
	return rows, nil
}

// reclaimDue starts a sweep off the beat when one is due. It never runs on the
// beat itself: a sweep asks git about many checkouts, and a beat that waited
// for that would be reported stalled (DG-1) — and a stalled beat stops
// settling everybody's tasks for the sake of a cleanup.
func (b *Maintenance) reclaimDue(ctx context.Context) {
	resources := b.runtime.ResourceService()
	resources.RunCleanup(ctx)
	if !resources.ReclaimAuto || !resources.Reclamation.Due(b.tasks.Now(), reclaimFirst, reclaimEvery) {
		return
	}
	resources.ScheduleCleanup(ctx, true)
	go func() {
		sweep, cancel := context.WithTimeout(context.WithoutCancel(ctx), ReclaimDeadline)
		defer cancel()
		_, _ = b.Reclaim(sweep, false)
	}()
}

// Reclaim runs one sweep. A dry run decides everything and removes nothing:
// no ref, no patch, no removal, no event, and the next real sweep starts
// where the last real one stopped. Its one trace is the unreferenced git
// objects a snapshot writes, which are content-addressed and collected by
// git's own gc.
func (b *Maintenance) Reclaim(ctx context.Context, dryRun bool) (brokerstate.ReclaimReport, error) {
	if err := brokerstate.Outside(); err != nil {
		return brokerstate.ReclaimReport{}, err
	}
	cursors, started := b.tasks.Resources.Reclamation.Begin()
	if !started {
		return brokerstate.ReclaimReport{}, ErrReclaimRunning
	}
	defer b.tasks.Resources.Reclamation.Stop()

	records, bad, err := b.tasks.Ledger(ctx)
	if err != nil {
		return brokerstate.ReclaimReport{}, err
	}
	rep := brokerstate.ReclaimReport{At: b.tasks.Now(), DryRun: dryRun, Grace: b.tasks.ReclaimGrace(), Decisions: []brokerstate.ReclaimDecision{},
		Foreign: []string{}, Unreadable: len(bad)}
	rd := b.beatService.Read(ctx)

	// Keep an independent cursor for each group. Candidates whose owner may
	// be proved idle go first; an unavailable terminal source cannot use up
	// their batch. Within each group the check resumes after the last task.
	sort.Slice(records, func(i, j int) bool {
		return reclaimOrder(&records[i]).Before(reclaimOrder(&records[j]))
	})
	groups := b.reclaimCandidates(ctx, records, rd, &rep)
	asked := 0
	for group, candidates := range groups {
		cursor := cursors[group]
		start := sort.Search(len(candidates), func(i int) bool {
			return cursor.Before(reclaimOrder(candidates[i].record))
		})
		for i := range candidates {
			if asked >= ReclaimSweepLimit || ctx.Err() != nil {
				rep.Deferred += len(candidates) - i
				break
			}
			candidate := candidates[(start+i)%len(candidates)]
			touched, deferred := b.reclaimCandidate(ctx, rd, candidate, &rep)
			if touched {
				asked++
			}
			if deferred {
				rep.Deferred++
			}
			cursors[group] = reclaimOrder(candidate.record)
		}
	}
	b.ReclaimMergedBranches(ctx, records, &rep, dryRun)
	b.runtime.ReclaimRootWorktrees(ctx, &rep, dryRun)
	b.runtime.ReclaimRootAssignmentCaches(ctx, &rep, dryRun)
	b.foreign(records, bad, &rep)

	if !dryRun {
		b.tasks.Resources.Reclamation.Save(rep, cursors)
	}
	return rep, nil
}

func reclaimOrder(r *brokerstate.Record) resourcesvc.ReclaimPosition {
	return resourcesvc.ReclaimPosition{Finished: r.FinishedAt, ID: r.ID}
}

type reclaimCandidate struct {
	record                             *brokerstate.Record
	checkout, scratch, artifacts, logs bool
}

func (b *Maintenance) reclaimCandidates(ctx context.Context, records []brokerstate.Record, rd brokerstate.Reading, rep *brokerstate.ReclaimReport) [2][]reclaimCandidate {
	var groups [2][]reclaimCandidate
	for i := range records {
		r := &records[i]
		if !r.State.Terminal() {
			if r.Worktree != nil {
				b.decide(ctx, rep, brokerstate.Kept(*r, brokerstate.ReclaimWorktree, r.Worktree.Path, brokerstate.WhyLive, nil), rep.DryRun)
			}
			if r.Dir != "" {
				b.decide(ctx, rep, brokerstate.Kept(*r, brokerstate.ReclaimTaskDir, filepath.Join(r.Dir, "work"), brokerstate.WhyLive, nil), rep.DryRun)
			}
			continue
		}
		candidate := reclaimCandidate{record: r}
		candidate.checkout = r.Worktree != nil && brokerstate.DirExists(r.Worktree.Path)
		candidate.scratch = r.Dir != "" && brokerstate.DirExists(filepath.Join(r.Dir, "work"))
		candidate.artifacts = r.Dir != "" &&
			(r.FinishedAt.IsZero() || !brokerstate.ArtifactRetentionState(r.State) || rep.At.Sub(ended(*r)) >= brokerstate.ArtifactRetention()) &&
			brokerstate.DirExists(filepath.Join(r.Dir, "artifacts"))
		candidate.logs = hasReclaimableCallbackFiles(r, rep.At)
		if !candidate.checkout && !candidate.scratch && !candidate.artifacts && !candidate.logs {
			if r.Dir != "" && r.Gate != nil && !rep.DryRun && ctx.Err() == nil {
				b.runtime.RecordTaskGoCacheDecision(ctx, *r, brokerstate.ReclaimDecision{}, rep.At)
			}
			continue
		}
		group := 0
		if _, why := brokerstate.OwnerTabEvidence(rd, *r); why != "" && r.Callback == nil {
			group = 1
		}
		groups[group] = append(groups[group], candidate)
	}
	return groups
}

func hasReclaimableCallbackFiles(r *brokerstate.Record, now time.Time) bool {
	if r.Callback == nil || r.Dir == "" || r.FinishedAt.IsZero() ||
		now.Sub(r.FinishedAt) < brokerstate.CallbackRetentionDays*24*time.Hour {
		return false
	}
	files := brokerstate.CallbackFiles{Dir: r.Dir}
	for _, path := range []string{files.Log(), files.Pid(), files.Exit(), files.Attempt(), files.Lock()} {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func (b *Maintenance) reclaimCandidate(ctx context.Context, rd brokerstate.Reading, candidate reclaimCandidate, rep *brokerstate.ReclaimReport) (touched, deferred bool) {
	r := *candidate.record
	record := func(d brokerstate.ReclaimDecision) {
		touched = touched || (d.Subject != "" && d.Reason != brokerstate.WhyLive)
		b.decide(ctx, rep, d, rep.DryRun)
	}
	if candidate.checkout {
		if ctx.Err() != nil {
			return touched, true
		}
		record(b.reclaimCheckout(ctx, rd, r, rep.At, rep.DryRun))
	}
	if candidate.scratch || (r.Gate != nil && r.Dir != "") {
		if ctx.Err() != nil {
			return touched, candidate.scratch || candidate.artifacts || candidate.logs
		}
		d := b.runtime.ReclaimTaskDir(ctx, rd, r, rep.At, rep.DryRun)
		record(d)
		if !rep.DryRun {
			b.runtime.RecordTaskGoCacheDecision(ctx, r, d, rep.At)
		}
	}
	if candidate.artifacts {
		if ctx.Err() != nil {
			return touched, true
		}
		record(b.runtime.ReclaimTaskArtifacts(ctx, rd, r, rep.At, rep.DryRun))
	}
	if candidate.logs {
		if ctx.Err() != nil {
			return touched, true
		}
		record(b.dispatch.ReclaimCallback(ctx, r, rep.At, rep.DryRun))
	}
	return touched, false
}

// decide adds one decision to the report and, on a real sweep, records it —
// with its event only when it is new or changed (#46).
func (b *Maintenance) decide(ctx context.Context, rep *brokerstate.ReclaimReport, d brokerstate.ReclaimDecision, dryRun bool) {
	if d.Subject == "" {
		return
	}
	rep.Decisions = append(rep.Decisions, d)
	switch d.Outcome {
	case brokerstate.ReclaimRemoved, brokerstate.ReclaimWouldRemove:
		rep.Removed++
		rep.BytesFreed += d.Bytes
	case brokerstate.ReclaimPreserved, brokerstate.ReclaimWouldPreserve:
		rep.Preserved++
		rep.BytesFreed += d.Bytes
	default:
		rep.Kept++
	}
	if dryRun || d.Reason == brokerstate.WhyLive {
		return
	}
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = brokerstate.RecordContext(ctx)
		defer cancel()
	}
	if err := b.MarkReclaim(ctx, d, rep.At); err != nil {
		log.Printf("orchestrator: the sweep's decision about %s %s (%s) could not be recorded: %v",
			d.Subject, d.Task, d.Outcome, err)
	}
}

// MarkReclaim records one decision, with its event when it is new.
func (b *Maintenance) MarkReclaim(ctx context.Context, d brokerstate.ReclaimDecision, at time.Time) error {
	return resourcesvc.MarkReclaim(ctx, b.tasks.Store, d, at)
}

// ended is when a task's work stopped changing: its settlement, or its
// landing when that came later.
func ended(r brokerstate.Record) time.Time {
	at := r.FinishedAt
	if r.Landing != nil && r.Landing.At.After(at) {
		at = r.Landing.At
	}
	return at
}

// ownerGone is whether the session that worked for a task is provably not on
// this machine any more, and the reason when it is not.
//
// Gone is two positive answers, from two owners of the truth:
//
//   - the tab. The source that owns the child's tab answered completely, in a
//     reading that saw at least one terminal, and the tab is not in it — or
//     the launcher itself answered that it never opened one (a spawn_failed
//     task with no tab recorded). A child whose tab was never recorded for
//     any other reason is unknown: "no id" is not "no process" (the Swift
//     app's D1 lost a working child's checkout to exactly that reading).
//   - the kernel. No process on this machine has its working directory
//     inside any of paths, as `lsof` answers it with every link resolved and
//     case folded — a person's shell in an iTerm2 tab this daemon cannot
//     read counts as much as the child. A process table that cannot be read
//     is unknown.
func (b *Maintenance) ownerGone(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, paths ...string) (bool, string, map[string]any) {
	return ownerGoneWithOccupancy(rd, r, func(paths ...string) (string, error) { return b.Occupied(ctx, paths...) }, paths...)
}

func ownerGoneWithOccupancy(rd brokerstate.Reading, r brokerstate.Record, occupied func(...string) (string, error), paths ...string) (bool, string, map[string]any) {
	return resourcesvc.OwnerGone(brokerstate.ResourceTabs(rd), brokerstate.ResourceTask(r), occupied, paths...)
}

// Occupied names a process working directory inside any of paths, or answers
// "" when the kernel's answer names none.
func (b *Maintenance) Occupied(ctx context.Context, paths ...string) (string, error) {
	targets := []string{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		targets = append(targets, foldPath(p))
	}
	if len(targets) == 0 {
		return "", nil
	}
	cwds, err := b.ReadProcessCWDs(ctx)
	if err != nil {
		return "", err
	}
	return occupiedFromCWDs(cwds, targets...), nil
}

// occupiedFromCWDs compares one process-table reading against a set of
// already folded target paths. A list projection can reuse the same reading
// instead of invoking lsof for every assignment.
func occupiedFromCWDs(cwds []string, targets ...string) string {
	for _, cwd := range cwds {
		folded := foldPath(cwd)
		for _, t := range targets {
			if folded == t || strings.HasPrefix(folded, t+"/") {
				return cwd
			}
		}
	}
	return ""
}

// foldPath is a path as this Mac's file system compares it: links resolved
// — through the deepest part of it that exists, so a directory made or
// removed since the kernel answered is still compared under the same
// spelling as its parent — and case folded, because APFS by default does
// not tell /tmp/A from /tmp/a and a comparison that does would miss a person
// standing there.
func foldPath(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			p = filepath.Join(resolved, rest)
			break
		}
		if parent := filepath.Dir(dir); parent == dir {
			break
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
	return strings.ToLower(p)
}

// lsofCWDs is every process's working directory as `lsof` lists it. A list
// with nothing in it is not an answer — this daemon has a working directory
// of its own — and neither is a failure with no output.
func lsofCWDs(ctx context.Context) ([]string, error) {
	cmd := exec.CommandContext(ctx, "lsof", "-n", "-P", "-w", "-d", "cwd", "-Fn")
	cmd.WaitDelay = capacity.ResourceProcessTableSecondsLimit * time.Second
	out, err := cmd.Output()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			paths = append(paths, strings.TrimPrefix(line, "n"))
		}
	}
	if len(paths) == 0 {
		if err == nil {
			err = errors.New("lsof listed no working directory at all")
		}
		return nil, err
	}
	// lsof exits 1 when some process could not be inspected; what it did
	// list is still the kernel's answer for this user's processes.
	return paths, nil
}

// The slot belongs to the read until it exits. A full pool with an abandoned
// read rejects new work and wakes callers already waiting for a slot.
type processTablePool struct {
	mu        sync.Mutex
	slots     chan struct{}
	abandoned int
	changed   chan struct{}
}

var processTable = processTablePool{
	slots:   make(chan struct{}, capacity.ResourceProcessTableReadsLimit),
	changed: make(chan struct{}),
}

func (p *processTablePool) stalled() bool {
	return len(p.slots) == cap(p.slots) && p.abandoned > 0
}

func (p *processTablePool) signal() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// ProcessTableReadStatus observes occupied slots and whether fresh reads are refused.
func ProcessTableReadStatus() (active int, stalled bool) {
	processTable.mu.Lock()
	defer processTable.mu.Unlock()
	return len(processTable.slots), processTable.stalled()
}

func (p *processTablePool) acquire(ctx context.Context) error {
	for {
		p.mu.Lock()
		switch {
		case ctx.Err() != nil:
			p.mu.Unlock()
			return ctx.Err()
		case p.stalled():
			p.mu.Unlock()
			return taskresources.Failure{Code: taskresource.ProcessTableStalled}
		case len(p.slots) < cap(p.slots):
			p.slots <- struct{}{}
			p.mu.Unlock()
			return nil
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *Maintenance) ReadProcessCWDs(parent context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(parent, capacity.ResourceProcessTableSecondsLimit*time.Second)
	defer cancel()
	classify := func(err error) error {
		if parent.Err() != nil {
			return parent.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return taskresources.Failure{Code: taskresource.ProcessTableTimeout, Cause: err}
		}
		return err
	}
	p := &processTable
	if err := p.acquire(ctx); err != nil {
		return nil, classify(err)
	}
	read := lsofCWDs
	if b.host.Processes != nil && b.host.Processes.SupportsCWDs() {
		read = b.host.Processes.CWDs
	}
	type result struct {
		paths []string
		err   error
	}
	done := make(chan result, 1)
	var finished, abandoned bool // protected by p.mu
	go func() {
		var paths []string
		err := ctx.Err()
		if err == nil {
			paths, err = read(ctx)
		}
		p.mu.Lock()
		finished = true
		<-p.slots
		if abandoned {
			p.abandoned--
		}
		p.signal()
		p.mu.Unlock()
		done <- result{paths, err}
	}()
	select {
	case got := <-done:
		if err := ctx.Err(); err != nil {
			return nil, classify(err)
		}
		return got.paths, classify(got.err)
	case <-ctx.Done():
		p.mu.Lock()
		if !finished {
			abandoned = true
			p.abandoned++
			if p.stalled() {
				p.signal()
			}
		}
		p.mu.Unlock()
		return nil, classify(ctx.Err())
	}
}

// listedCheckout is the repository's own entry for a checkout, found by the
// path as recorded or as resolved. Absent is an answer; an error is not.
func (b *Maintenance) listedCheckout(ctx context.Context, repo, path string) (*repository.WorktreeEntry, error) {
	list, err := b.tasks.Resources.Git.Worktrees(ctx, repo)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{filepath.Clean(path): true}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		want[resolved] = true
	}
	for i := range list {
		p := list[i].Path
		if want[p] {
			return &list[i], nil
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil && want[resolved] {
			return &list[i], nil
		}
	}
	return nil, nil
}

// reclaimCheckout decides one task's checkout and, on a real sweep, carries
// the decision out. The questions are asked cheapest first, and the first
// that has no positive answer keeps the checkout.
func (b *Maintenance) reclaimCheckout(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, dryRun bool) brokerstate.ReclaimDecision {
	w := r.Worktree
	path := w.Path
	if !r.State.Terminal() {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyLive, nil)
	}
	if !brokerstate.DirExists(path) {
		// Nothing to take — removed by an earlier sweep, or never made. Not a
		// decision, and not said again every sweep (#46).
		return brokerstate.ReclaimDecision{}
	}
	if !brokerstate.OwnedPath(b.tasks.WorktreeRoot(), path, r.ID) {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyPathNotOwned, map[string]any{"root": b.tasks.WorktreeRoot()})
	}
	if at := ended(r); now.Sub(at) < b.tasks.ReclaimGrace() {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyGrace, map[string]any{"ended_at": at.Unix(),
			"grace_seconds": int(b.tasks.ReclaimGrace().Seconds())})
	}
	gone, why, owner := b.ownerGone(ctx, rd, r, path, r.Dir)
	if !gone {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, why, map[string]any{"owner": owner})
	}
	if presence, why := b.worktreeUse(ctx, path); why != "" {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, why, map[string]any{"open_files": presence})
	}
	entry, err := b.listedCheckout(ctx, w.Repository, path)
	if err != nil {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyUnreadable, map[string]any{"worktree_list": err.Error()})
	}
	if entry == nil || entry.Locked {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyPathNotOwned,
			map[string]any{"listed_by_repository": entry != nil, "locked": entry != nil && entry.Locked})
	}
	// A repository inside the checkout holds work its snapshot cannot see,
	// and a filter decides what "unchanged" means by running a program the
	// repository chose: either way the checkout's contents are not known.
	if nested, err := b.tasks.Resources.Git.NestedRepository(path); err != nil || nested != "" {
		ev := map[string]any{"nested": nested}
		if err != nil {
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyUnreadable, map[string]any{"walk": err.Error()})
		}
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyNested, ev)
	}
	if filtered, err := b.tasks.Resources.Git.Filtered(ctx, path); err != nil || filtered {
		if err != nil {
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyUnreadable, map[string]any{"attributes": err.Error()})
		}
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyFiltered, nil)
	}
	snap, err := b.tasks.Resources.Git.SnapshotCheckout(ctx, path)
	if err != nil {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyUnreadable, map[string]any{"snapshot": err.Error()})
	}
	if w.Detached {
		evidence := map[string]any{
			"owner": owner, "repository": w.Repository, "base": w.Base,
			"head": snap.Head, "head_tree": snap.HeadTree, "tree": snap.Tree, "dirty": snap.Dirty(),
			"listed_branch": entry.Branch, "detached": entry.Detached,
		}
		if r.Gate == nil || !entry.Detached || snap.Head != w.Base || snap.HeadTree != r.Gate.Candidate.Tree || snap.Dirty() {
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyChanged, evidence)
		}
		bytes, _ := dirBytes(path)
		decision := brokerstate.ReclaimDecision{Task: r.ID, Subject: brokerstate.ReclaimWorktree, Path: path, Bytes: bytes,
			Evidence: evidence, Reason: brokerstate.WhyEmpty}
		if dryRun {
			decision.Outcome = brokerstate.ReclaimWouldRemove
			return decision
		}
		return b.RemoveCheckout(ctx, r, snap, decision)
	}
	tip, tipErr := b.tasks.Resources.Git.RefCommit(ctx, w.Repository, "refs/heads/"+w.Branch)
	evidence := map[string]any{
		"owner": owner, "repository": w.Repository, "branch": w.Branch, "base": w.Base,
		"head": snap.Head, "head_tree": snap.HeadTree, "tree": snap.Tree, "dirty": snap.Dirty(),
		"listed_branch": entry.Branch, "detached": entry.Detached,
	}
	if tipErr == nil {
		evidence["branch_tip"] = tip
	}
	bytes, _ := dirBytes(path)
	decision := brokerstate.ReclaimDecision{Task: r.ID, Subject: brokerstate.ReclaimWorktree, Path: path, Bytes: bytes, Evidence: evidence}

	onBranch := tipErr == nil && tip == snap.Head
	if r.BotWorker() {
		if snap.Dirty() || !onBranch || r.Landing == nil || r.Landing.Target != "main" ||
			r.Landing.DeliveryHead != snap.Head || !b.landedOnTarget(ctx, r, snap.Head, evidence) {
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, "bot_worktree_not_landed_clean", evidence)
		}
		decision.Reason = brokerstate.WhyLanded
		if dryRun {
			decision.Outcome = brokerstate.ReclaimWouldRemove
			return decision
		}
		return b.RemoveCheckout(ctx, r, snap, decision)
	}
	if !snap.Dirty() && onBranch {
		// Everything the checkout holds is a commit on the delivery branch,
		// which stays. Landed and empty need nothing more; anything else also
		// gets a preservation branch, because once the checkout is gone git
		// no longer refuses to delete the branch it had checked out.
		switch {
		case b.landedOnTarget(ctx, r, snap.Head, evidence):
			decision.Reason = brokerstate.WhyLanded
		default:
			n, known := b.tasks.Resources.Git.Commits(ctx, w.Repository, w.Base, w.Branch)
			if known {
				evidence["commits_over_base"] = n
			}
			if known && n == 0 {
				decision.Reason = brokerstate.WhyEmpty
			} else {
				decision.Reason = brokerstate.WhyCommittedOnBranch
			}
		}
		if dryRun {
			decision.Outcome = brokerstate.ReclaimWouldRemove
			return decision
		}
		if decision.Reason == brokerstate.WhyCommittedOnBranch {
			if err := b.keepRef(ctx, r, snap.Head, snap.Tree); err != nil {
				evidence["preserve"] = err.Error()
				return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyPreserveFail, evidence)
			}
			evidence["preservation_branch"] = PreservationBranch(r.ID)
		}
		return b.RemoveCheckout(ctx, r, snap, decision)
	}

	// Edits, untracked files, or a checkout that moved off its branch: kept
	// on a preservation branch and a proved patch before anything is removed.
	if dryRun {
		decision.Outcome, decision.Reason = brokerstate.ReclaimWouldPreserve, brokerstate.WhyPreserved
		return decision
	}
	if err := b.preserve(ctx, r, snap, evidence); err != nil {
		evidence["preserve"] = err.Error()
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, path, brokerstate.WhyPreserveFail, evidence)
	}
	decision.Reason = brokerstate.WhyPreserved
	d := b.RemoveCheckout(ctx, r, snap, decision)
	if d.Outcome == brokerstate.ReclaimRemoved {
		d.Outcome = brokerstate.ReclaimPreserved
	}
	return d
}

// keepRef points the task's preservation branch at commit, or finds it
// already there holding exactly tree.
func (b *Maintenance) keepRef(ctx context.Context, r brokerstate.Record, commit, tree string) error {
	ref := "refs/heads/" + PreservationBranch(r.ID)
	err := b.tasks.Resources.Git.CreateRef(ctx, r.Worktree.Repository, ref, commit)
	if !errors.Is(err, repository.ErrRefExists) {
		return err
	}
	// A sweep that died after the ref and before the removal left it. It may
	// stand for this snapshot only if it holds exactly this tree.
	existing, err := b.tasks.Resources.Git.RefCommit(ctx, r.Worktree.Repository, ref)
	if err != nil {
		return err
	}
	have, err := b.tasks.Resources.Git.Tree(ctx, r.Worktree.Repository, existing)
	if err != nil || have != tree {
		return errors.New("the preservation branch " + PreservationBranch(r.ID) + " already holds something else")
	}
	return nil
}

// PreservationBranch is where a reclaimed checkout's edits are kept.
func PreservationBranch(taskID string) string { return "clawdline/reclaimed/" + taskID }

// ReclaimedDir is where a reclaimed checkout's patch and manifest are kept:
// beside the checkouts, under this daemon's state root.
func (b *Maintenance) ReclaimedDir() string { return filepath.Join(b.tasks.Dir, "reclaimed") }

// preserve keeps what a checkout holds beyond its commit, and proves it did.
//
// Two copies, because each survives what the other does not: a commit on a
// branch in the repository (the tree exactly, reachable with every git tool,
// and gone if somebody deletes the branch), and a patch under this daemon's
// state root with a manifest naming its hash (readable without the
// repository's refs, and gone if somebody deletes the directory). The patch is
// proved before either is trusted: applied to the commit it was taken from, it
// must give exactly the snapshot's tree.
func (b *Maintenance) preserve(ctx context.Context, r brokerstate.Record, snap repository.Snapshot, evidence map[string]any) error {
	repo := r.Worktree.Repository
	commit, err := b.tasks.Resources.Git.CommitTree(ctx, repo, snap.Tree, snap.Head,
		"Clawdline: what task "+r.ID+"'s checkout held when it was reclaimed\n\n"+
			"Branch "+r.Worktree.Branch+", checkout "+r.Worktree.Path+".\n")
	if err != nil {
		return err
	}
	if err := b.keepRef(ctx, r, commit, snap.Tree); err != nil {
		return err
	}
	if existing, err := b.tasks.Resources.Git.RefCommit(ctx, repo, "refs/heads/"+PreservationBranch(r.ID)); err == nil {
		commit = existing
	}
	patch, err := b.tasks.Resources.Git.BinaryDiff(ctx, repo, snap.Head, commit)
	if err != nil {
		return err
	}
	proved, err := b.tasks.Resources.Git.ApplyToTree(ctx, repo, snap.Head, patch)
	if err != nil {
		return errors.New("the patch did not apply to the commit it was taken from: " + err.Error())
	}
	if proved != snap.Tree {
		return errors.New("the patch applied to " + snap.Head + " gives tree " + proved + ", not " + snap.Tree)
	}
	dir := filepath.Join(b.ReclaimedDir(), r.ID, strings.Join([]string{
		time.Now().UTC().Format("20060102T150405Z"), shortRandom()}, "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sum := sha256.Sum256(patch)
	manifest := map[string]any{
		"clawdline_reclaimed_checkout": 1,
		"task":                         r.ID,
		"repository":                   repo,
		"checkout":                     r.Worktree.Path,
		"branch":                       r.Worktree.Branch,
		"base":                         r.Worktree.Base,
		"head":                         snap.Head,
		"tree":                         snap.Tree,
		"preservation_branch":          PreservationBranch(r.ID),
		"preservation_commit":          commit,
		"patch": map[string]any{
			"file": "delta.patch", "bytes": len(patch), "sha256": hex.EncodeToString(sum[:]),
			"applies_to": snap.Head, "gives_tree": proved,
		},
		"not_kept":   "files the repository ignores",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}
	body, _ := json.MarshalIndent(manifest, "", "  ")
	if err := brokerstate.WriteFileSync(filepath.Join(dir, "delta.patch"), patch); err != nil {
		return err
	}
	if err := brokerstate.WriteFileSync(filepath.Join(dir, "manifest.json"), append(body, '\n')); err != nil {
		return err
	}
	// Read back: the file on disk is the one whose hash the manifest names.
	if back, err := os.ReadFile(filepath.Join(dir, "delta.patch")); err != nil || sha256.Sum256(back) != sum {
		return errors.New("the saved patch does not read back as written")
	}
	evidence["preservation_branch"] = PreservationBranch(r.ID)
	evidence["preservation_commit"] = commit
	evidence["patch"] = filepath.Join(dir, "delta.patch")
	evidence["patch_sha256"] = hex.EncodeToString(sum[:])
	evidence["patch_bytes"] = len(patch)
	evidence["patch_gives_tree"] = proved
	return nil
}

// RemoveCheckout removes a checkout whose contents were just accounted for —
// but only if a second reading still gives the tree the decision rested on,
// the kernel still names nobody inside it, and the intent to remove it is
// recorded first. A child or a person writing into it, or standing in it,
// between the two readings keeps it.
func (b *Maintenance) RemoveCheckout(ctx context.Context, r brokerstate.Record, snap repository.Snapshot, d brokerstate.ReclaimDecision) brokerstate.ReclaimDecision {
	again, err := b.tasks.Resources.Git.SnapshotCheckout(ctx, d.Path)
	if err != nil || again.Head != snap.Head || again.Tree != snap.Tree {
		ev := d.Evidence
		if err != nil {
			ev["second_snapshot"] = err.Error()
		} else {
			ev["second_head"], ev["second_tree"] = again.Head, again.Tree
		}
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyChanged, ev)
	}
	if inside, err := b.Occupied(ctx, d.Path); err != nil || inside != "" {
		d.Evidence["second_process_table"] = inside
		if err != nil {
			d.Evidence["second_process_table"] = err.Error()
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, resourcesvc.ProcessTableReclaimReason(err), d.Evidence)
		}
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyOwnerPresent, d.Evidence)
	}
	if err := brokerstate.Outside(); err != nil {
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyRemoveFailed, map[string]any{"error": err.Error()})
	}
	intent := d
	intent.Outcome = brokerstate.ReclaimRemoving
	if err := b.MarkReclaim(ctx, intent, b.tasks.Now()); err != nil {
		d.Evidence["intent"] = err.Error()
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyUnrecorded, d.Evidence)
	}
	// Its own clock, on a context no caller can cancel: a request that gives
	// up must not kill a removal halfway through.
	rm, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
	defer cancel()
	remove := b.tasks.Resources.Git.RemoveWorktree
	if r.BotWorker() {
		if code := b.runtime.ProveWorkAutoCloseChild(rm, r); code != "" {
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, code, d.Evidence)
		}
		remove = b.tasks.Resources.Git.RemoveCleanWorktree
	}
	if presence, why := b.worktreeUse(rm, d.Path); why != "" {
		d.Evidence["open_files"] = presence
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, why, d.Evidence)
	}
	if r.Worktree.Detached {
		if err := brokerstate.MakeTreeOwnerWritable(d.Path); err != nil {
			d.Evidence["permissions"] = err.Error()
			return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyRemoveFailed, d.Evidence)
		}
	}
	if err := remove(rm, r.Worktree.Repository, d.Path); err != nil {
		d.Evidence["remove"] = err.Error()
		return brokerstate.Kept(r, brokerstate.ReclaimWorktree, d.Path, brokerstate.WhyRemoveFailed, d.Evidence)
	}
	_ = b.tasks.Resources.Git.PruneWorktrees(rm, r.Worktree.Repository)
	d.Outcome = brokerstate.ReclaimRemoved
	return d
}

func (b *Maintenance) worktreeUse(ctx context.Context, path string) (presence, reason string) {
	read, cancel := context.WithTimeout(ctx, capacity.ResourceProcessTableSecondsLimit*time.Second)
	defer cancel()
	switch presence := b.runtime.ResourceUsePresence(read, path); presence {
	case "absent":
		return presence, ""
	case "present":
		return presence, brokerstate.WhyOwnerPresent
	default:
		return presence, brokerstate.WhyOwnerUnknown
	}
}

// foreign counts what is under the checkout and task roots that no record
// names. It is never touched: nothing about it can be proved to be ours.
func (b *Maintenance) foreign(records []brokerstate.Record, bad []brokerstate.Unreadable, rep *brokerstate.ReclaimReport) {
	known := map[string]bool{}
	for _, r := range records {
		if r.Worktree != nil {
			known[filepath.Clean(r.Worktree.Path)] = true
		}
		if r.Dir != "" {
			known[filepath.Clean(r.Dir)] = true
		}
	}
	unreadable := map[string]bool{}
	for _, u := range bad {
		unreadable[u.ID] = true
	}
	note := func(path string) {
		if known[filepath.Clean(path)] {
			return
		}
		if unreadable[filepath.Base(path)] {
			return
		}
		rep.ForeignCount++
		if len(rep.Foreign) < reclaimForeignLimit {
			rep.Foreign = append(rep.Foreign, path)
		}
	}
	if slugs, err := os.ReadDir(b.tasks.WorktreeRoot()); err == nil {
		for _, slug := range slugs {
			if !slug.IsDir() {
				continue
			}
			entries, err := os.ReadDir(filepath.Join(b.tasks.WorktreeRoot(), slug.Name()))
			if err != nil {
				continue
			}
			for _, e := range entries {
				note(filepath.Join(b.tasks.WorktreeRoot(), slug.Name(), e.Name()))
			}
		}
	}
	if entries, err := os.ReadDir(brokerstate.TaskRoot(b.tasks.Resources.Tasks)); err == nil {
		for _, e := range entries {
			note(filepath.Join(brokerstate.TaskRoot(b.tasks.Resources.Tasks), e.Name()))
		}
	}
}

// dirBytes is the apparent size of everything under path, without following
// a link. The second answer is false when part of it could not be read.
func dirBytes(path string) (int64, bool) {
	var total int64
	whole := true
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			whole = false
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, whole
}

func shortRandom() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// ReclaimedDirty is what the sweep recorded about a checkout it took: whether
// the checkout held anything beyond its commit, and where that was kept. The
// second answer is false when the sweep has no record of taking it — a
// checkout gone some other way is unknown, as it always was.
func (b *Maintenance) ReclaimedDirty(ctx context.Context, taskID string) (dirty bool, kept string, known bool) {
	row, err := b.tasks.Store.ReclaimOf(ctx, taskID, brokerstate.ReclaimWorktree)
	if err != nil {
		return false, "", false
	}
	switch row.Outcome {
	case brokerstate.ReclaimPreserved:
		return true, PreservationBranch(taskID), true
	case brokerstate.ReclaimRemoved:
		return false, "", true
	}
	return false, "", false
}

// OccupancySnapshot reads process directories once on demand. Each owner
// check or projection gets a fresh snapshot, with any error shared by its rows.
func (b *Maintenance) OccupancySnapshot(ctx context.Context) func(...string) (string, error) {
	var cwds []string
	var cwdErr error
	read := false
	return func(paths ...string) (string, error) {
		targets := make([]string, 0, len(paths))
		for _, path := range paths {
			if path != "" {
				targets = append(targets, foldPath(path))
			}
		}
		if len(targets) == 0 {
			return "", nil
		}
		if !read {
			read = true
			start := time.Now()
			cwds, cwdErr = b.ReadProcessCWDs(ctx)
			if t := inventoryTimingOf(ctx); t != nil {
				t.Occupancy += time.Since(start)
			}
		}
		if cwdErr != nil {
			return "", cwdErr
		}
		return occupiedFromCWDs(cwds, targets...), nil
	}
}
