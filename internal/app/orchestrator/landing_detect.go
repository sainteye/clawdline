package orchestrator

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The landings the broker records by itself.
//
// A landing was settled only when somebody asked: a root that forgot, or a
// root that tried to close. Read in root transcripts on 2026-09-25: one root
// was refused sixteen times, the person pressed close six times and got
// `409 close_blocked` each time, and settling took 48 calls through
// `commit_unresolved`, `bad_request`, `carrier_commit_mismatch` and
// `nothing_delivered` — for nineteen rows whose code had long been merged.
// Only the record was missing, and the record is a question git answers.
//
// So the beat asks it. For a finished task whose landing is still pending and
// whose delivery branch can be read, when that branch's head is an ancestor of
// its target, the broker records `landed` through the route's own gate
// (land): whatever the route would refuse, this refuses too, because it is the
// same code. A delivery that is not an ancestor but whose every commit is on
// the target by patch-id, and whose paths the target's tree keeps, is
// recorded `incorporated` the same way (detectEquivalent); an empty one is
// `nothing_to_land` when settleEmpty may say so. It records nothing else. A
// branch that is gone, a repository that cannot be read, a delivery git does
// not find on the target and a target it cannot name are each left pending,
// for a root to decide.
//
// The target is the record's when the root named one (D19). A pending landing
// opens without one, and the broker does not fill it with the repository's
// HEAD. It names a target only when git proves there is exactly one branch it
// could be: the one local branch, outside the broker's own task branches and
// outside every branch checked out in a linked worktree (somebody's
// integration still in progress), whose history holds the delivery. Two such
// branches, or none, is a root's decision.

const (
	// landingDetectEvery is how many passes apart the beat looks, starting
	// with the first: once a minute at the five-second tick. A merge is not
	// in a hurry to be recorded, and the question costs a few git processes a
	// task.
	landingDetectEvery = 12
	// landingDetectLimit is how many pending landings one look puts git
	// questions to. The rest are the next look's, which starts after the
	// last one examined, so every row is reached however long the list is.
	landingDetectLimit = 16
	// landingDetectTimeout bounds the git questions about one task. One
	// repository that hangs costs one task's slot, not the pass.
	landingDetectTimeout = 10 * time.Second
)

// landingDetectNowBudget bounds one immediate look (DetectLandingsFor) as a
// whole: it runs inside an `item finish` or `item phase deploying` request,
// and sixteen tasks at ten seconds each would hold that request for nearly
// three minutes. Tasks not asked before it runs out are answered as not
// asked, and the beat reaches them on its next look. A var so a test can
// spend it.
var landingDetectNowBudget = 20 * time.Second

// landingDetectNote is the note a detected landing carries.
const landingDetectNote = "recorded by the broker: the delivery branch was merged into its target"

// landingDetectState is the detector's memory: where the last look stopped,
// and what it last said about each task in the log. In memory only — a restart
// looks again from the start and may say each failure once more.
type landingDetectState struct {
	mu     sync.Mutex
	cursor string
	logged map[string]string
	// said is how many lines it has logged, for a test to count.
	said int
}

// detectLandingsDue runs a look on the passes it is due.
func (b *Broker) detectLandingsDue(ctx context.Context, number int64) int {
	if number%landingDetectEvery != 1 {
		return 0
	}
	return b.detectLandings(ctx)
}

// detectLandings is one look: at most landingDetectLimit pending landings,
// each asked of git under its own deadline. It answers how many it recorded.
func (b *Broker) detectLandings(ctx context.Context) int {
	// Only the rows that owe a landing: the beat's cost stays what is still
	// open, never the length of the history (G33).
	rows, err := b.Store.BrokerTasksOwingLanding(ctx)
	if err != nil {
		return 0
	}
	var owed []Record
	for _, row := range rows {
		if r, err := Decode(row.Record); err == nil && detectable(r) {
			owed = append(owed, r)
		}
	}
	sort.Slice(owed, func(i, j int) bool { return owed[i].ID < owed[j].ID })

	s := &b.landingDetect
	s.mu.Lock()
	cursor := s.cursor
	// A task no longer owed has nothing left to be said about it.
	still := make(map[string]bool, len(owed))
	for _, r := range owed {
		still[r.ID] = true
	}
	for id := range s.logged {
		if !still[id] {
			delete(s.logged, id)
		}
	}
	s.mu.Unlock()

	// Round robin: start after the last one examined, wrap once.
	start := sort.Search(len(owed), func(i int) bool { return owed[i].ID > cursor })
	landed := 0
	for n := 0; n < len(owed) && n < landingDetectLimit; n++ {
		if ctx.Err() != nil {
			break
		}
		r := owed[(start+n)%len(owed)]
		s.mu.Lock()
		s.cursor = r.ID
		s.mu.Unlock()
		ok, err := b.detectLanding(ctx, r)
		b.sayOnce(r.ID, err)
		if ok {
			landed++
		}
	}
	return landed
}

// detectable is a record the detector may look at: finished, owing a
// pending landing, on a branch of its own.
func detectable(r Record) bool {
	return r.State.Terminal() && r.Landing != nil && r.Landing.State == LandingPending &&
		r.Worktree != nil && r.Worktree.Branch != "" && r.Worktree.Repository != "" && r.Worktree.Base != ""
}

// detectLanding asks git about one task and records `landed` when the delivery
// is on its target. false with a nil error is "not landed yet, or not the
// broker's to say"; an error is a question git could not answer, or a gate
// that refused what git had just shown, and is said once.
func (b *Broker) detectLanding(parent context.Context, r Record) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, landingDetectTimeout)
	defer cancel()
	w := r.Worktree
	repo := w.Repository

	head := b.deliveryHead(ctx, w)
	if !head.known {
		return false, errors.New("its delivery branch " + w.Branch + " could not be read")
	}
	if head.commit == "" {
		// The branch is gone: what it held is a root's to say.
		return false, nil
	}
	if under, err := b.Resources.Git.IsAncestor(ctx, repo, head.commit, w.Base); err != nil {
		return false, errors.New("git could not compare its delivery with its base: " + err.Error())
	} else if under {
		// An empty delivery: abandoned is a root's to say. nothing_to_land is
		// ours only for a child that declared no writes (settleEmpty).
		_, err := b.settleEmpty(ctx, r)
		return false, err
	}

	target := r.Landing.Target
	if target == "" {
		named, err := b.onlyTarget(ctx, repo, head.commit)
		if err != nil {
			return false, err
		}
		if named == "" {
			// No branch holds the head itself; one may hold its patches.
			line, err := b.primaryLine(ctx, repo)
			if err != nil || line == "" {
				return false, err
			}
			return b.detectEquivalent(ctx, r, head.commit, line)
		}
		target = named
	} else if on, err := b.Resources.Git.IsAncestor(ctx, repo, head.commit, "refs/heads/"+target); err != nil {
		return false, errors.New("git could not compare its delivery with " + target + ": " + err.Error())
	} else if !on {
		return b.detectEquivalent(ctx, r, head.commit, target)
	}
	tip, err := b.Resources.Git.ResolveCommit(ctx, repo, "refs/heads/"+target)
	if err != nil {
		return false, errors.New("its target " + target + " could not be resolved")
	}

	// The route's own gate, with the orchestrator's credential, which is what
	// the broker is. Land (the exported one) is not called: a landing the
	// root recorded closes the root's completion notice as read, and the
	// broker noticing a merge is not the root reading anything.
	_, err = b.land(ctx, r.ID, LandingRequest{State: string(LandingLanded), Target: target, Commit: tip,
		Note: landingDetectNote, Machine: true})
	if err != nil {
		var ref Refusal
		if errors.As(err, &ref) && ref.Code == "stale_write" {
			// Somebody wrote this landing while git was asked; the next look
			// reads what they wrote.
			return false, nil
		}
		return false, errors.New("the landing gate refused a merged delivery: " + err.Error())
	}
	return true, nil
}

// landingEmptyNote is the note an automatic nothing_to_land carries.
const landingEmptyNote = "recorded by the broker: it declared no writes, its branch carries nothing past " +
	"its base and its checkout holds no change"

// landingUnopenedNote is the note nothing_to_land carries for a task whose
// tab never opened.
const landingUnopenedNote = "recorded by the broker: its tab never opened, its branch carries nothing past " +
	"its base and its checkout holds no change"

// tabNeverOpened is a task that failed before any tab was opened for it: no
// assistant ever ran in its checkout, whatever it declared it would write.
// The same evidence reclaim.go reads as "never_opened".
func tabNeverOpened(r Record) bool {
	return r.State == StateSpawnFailed && r.ChildTerminalID == "" && r.SpawnedAt.IsZero()
}

// unopenedEvidence answers, for a task about to settle spawn_failed before
// its tab opened, whether it is one and what its own branch and checkout show
// it wrote — empty when they show nothing (nothingToLandRefusal). Asked
// before the settling write, as readOnlyEvidence is, since git is slow.
func (b *Broker) unopenedEvidence(ctx context.Context, id string, state State) (unopened bool, wrote string) {
	if state != StateSpawnFailed {
		return false, ""
	}
	r, _, err := b.Record(ctx, id)
	if err != nil || r.Worktree == nil || r.State.Terminal() || r.ChildTerminalID != "" || !r.SpawnedAt.IsZero() {
		return false, ""
	}
	return true, b.nothingToLandRefusal(ctx, r)
}

// settleEmpty records `nothing_to_land` for a child that had nothing to land,
// and answers whether it did.
//
// Read on 2026-10-02: a read-only child (claims "") finished,
// and its root was told to "commit in <worktree> before the sweep takes it, or
// record abandoned" — for a checkout that held nothing, through a route no
// command reaches. Whether there is anything to land is a question git
// answers, so the broker asks it, through the route's own gate (land): the
// gate refuses `wrote_to_repository` for a branch that carries a commit, a
// checkout with a change in it, or either one it could not read, and every
// refusal leaves the landing pending for a root.
//
// Only for a child that said it would write nothing — `--claims ""`, known
// and empty. One that declared paths and wrote none of them may have failed
// to do its work, and abandoned is the honest word for that, which is the
// root's to choose. Only for a child that finished by itself, too: one that
// timed out or was cancelled may still have a tab writing to its checkout.
//
// And for a task whose tab never opened (tabNeverOpened), whatever it
// declared: nobody ran in its checkout, so a declared path unwritten is not
// work left undone. Read on 2026-11-25: four such tasks, killed with the
// daemon that admitted them, sat in a Bot's pending-integration count with
// nothing on their branches.
func (b *Broker) settleEmpty(ctx context.Context, r Record) (bool, error) {
	if r.Landing == nil || r.Landing.State != LandingPending || r.Landing.Target != "" || r.Worktree == nil {
		return false, nil
	}
	note := landingEmptyNote
	switch {
	case tabNeverOpened(r):
		note = landingUnopenedNote
	case r.State != StateSuccess && r.State != StateFailure:
		return false, nil
	default:
		if declared, known := r.DeclaredWrites(); !known || len(declared) > 0 {
			return false, nil
		}
	}
	_, err := b.land(ctx, r.ID, LandingRequest{State: string(LandingNothingToLand), Note: note,
		Machine: true})
	if err != nil {
		var ref Refusal
		if errors.As(err, &ref) && (ref.Code == "wrote_to_repository" || ref.Code == "stale_write") {
			// It wrote something, or could not be read, or somebody else
			// settled it meanwhile: the record says which, for a root.
			return false, nil
		}
		return false, errors.New("the landing gate refused nothing_to_land: " + err.Error())
	}
	return true, nil
}

// onlyTarget names the one branch a delivery can have landed on, or "" when
// git shows none or more than one.
func (b *Broker) onlyTarget(ctx context.Context, repo, head string) (string, error) {
	branches, err := b.Resources.Git.BranchesContaining(ctx, repo, head)
	if err != nil {
		return "", errors.New("git could not list the branches that hold its delivery: " + err.Error())
	}
	if len(branches) == 0 {
		return "", nil
	}
	checkouts, err := b.Resources.Git.Worktrees(ctx, repo)
	if err != nil {
		return "", errors.New("git could not list the repository's checkouts: " + err.Error())
	}
	// Every checkout after the first is linked, and a branch checked out in
	// one is somebody's work in progress — an integration not yet finished.
	busy := map[string]bool{}
	primary := ""
	for i, c := range checkouts {
		if i == 0 {
			primary = strings.TrimPrefix(c.Branch, "refs/heads/")
		}
		if i > 0 && c.Branch != "" && filepath.Clean(c.Path) != filepath.Clean(repo) {
			busy[strings.TrimPrefix(c.Branch, "refs/heads/")] = true
		}
	}
	tasks := BranchName("")
	named := ""
	for _, name := range branches {
		if strings.HasPrefix(name, tasks) || busy[name] {
			continue
		}
		if named != "" {
			return "", nil
		}
		named = name
	}
	// The one candidate must also be what the primary checkout has out — the
	// line work lands on. A branch nobody has checked out that happens to be
	// the only holder is more often an integration a root parked than the
	// target: recording it would settle a landing before the work reached
	// the line everybody reads.
	if named != primary {
		return "", nil
	}
	return named, nil
}

// primaryLine is the branch the primary checkout has out — the line work
// lands on — or "" when it has none a delivery could be compared with: a
// detached checkout, or one of the broker's own task branches. It is the one
// target a patch-equivalent delivery is looked for on when the record names
// none (D19): onlyTarget asks which branches hold the head itself, which no
// branch does once the delivery was cherry-picked.
func (b *Broker) primaryLine(ctx context.Context, repo string) (string, error) {
	checkouts, err := b.Resources.Git.Worktrees(ctx, repo)
	if err != nil {
		return "", errors.New("git could not list the repository's checkouts: " + err.Error())
	}
	if len(checkouts) == 0 {
		return "", nil
	}
	line := strings.TrimPrefix(checkouts[0].Branch, "refs/heads/")
	if line == "" || strings.HasPrefix(line, BranchName("")) {
		return "", nil
	}
	return line, nil
}

// sayOnce logs what went wrong with one task the first time it is said, and
// forgets it once the task looks fine again.
func (b *Broker) sayOnce(id string, err error) {
	s := &b.landingDetect
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.logged, id)
		return
	}
	msg := err.Error()
	if s.logged[id] == msg {
		return
	}
	if s.logged == nil {
		s.logged = map[string]string{}
	}
	s.logged[id] = msg
	s.said++
	log.Printf("orchestrator: landing detection: task %s: %s", id, msg)
}

// LandingDetection is what one immediate look said about one task.
type LandingDetection struct {
	Task string
	// Landed says the look recorded the task landed.
	Landed bool
	// Reason says why it did not, in words for the refusal a root reads:
	// git could not answer, or the delivery is not on a target yet.
	Reason string
}

// DetectLandingsFor asks git now, for the given tasks, the question the beat
// asks once a minute (detectLandings): `item finish` and `item phase
// deploying` right after a merge should not wait for the next look. Each
// task goes through detectLanding, so whatever the beat would refuse this
// refuses too, and like the beat it never closes the root's completion
// notice (Land is not called). Only tasks the beat would look at are asked;
// at most landingDetectLimit of them, each under landingDetectTimeout, all
// under landingDetectNowBudget.
//
// A failed look is not a refusal: the caller goes on, and the step it takes
// answers from what is recorded. The answer says what each look found, for
// that refusal to repeat.
func (b *Broker) DetectLandingsFor(ctx context.Context, ids []string) []LandingDetection {
	if b == nil || b.Resources.Git == nil || b.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, landingDetectNowBudget)
	defer cancel()
	var out []LandingDetection
	for _, id := range ids {
		if len(out) >= landingDetectLimit {
			break
		}
		if ctx.Err() != nil {
			out = append(out, LandingDetection{Task: id,
				Reason: "it was not asked: this look ran out of its time; the broker looks again within a minute"})
			continue
		}
		r, _, err := b.Record(ctx, id)
		if err != nil {
			out = append(out, LandingDetection{Task: id, Reason: "its record could not be read"})
			continue
		}
		if !detectable(r) {
			continue
		}
		ok, err := b.detectLanding(ctx, r)
		b.sayOnce(r.ID, err)
		d := LandingDetection{Task: r.ID, Landed: ok}
		switch {
		case err != nil:
			d.Reason = err.Error()
		case !ok:
			d.Reason = "its delivery branch " + r.Worktree.Branch + " is not yet on a target branch the broker can name, by ancestry or by patch-equivalent commits it keeps"
		}
		out = append(out, d)
	}
	return out
}
