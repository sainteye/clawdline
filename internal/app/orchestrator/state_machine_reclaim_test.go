package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

const machineGrace = 3 * time.Minute

type machineCheckout struct {
	id       string
	path     string
	finished time.Time
	landedAt time.Time
	onTarget bool
	dirty    bool
	removed  bool
}

func (c machineCheckout) eligible(now time.Time) bool {
	return !c.finished.IsZero() && !c.landedAt.IsZero() && !now.Before(c.landedAt.Add(machineGrace)) && c.onTarget && !c.dirty
}

func (m *brokerMachine) moveCheckout(op machineOp, slot int) {
	m.t.Helper()
	c := &m.checkouts[slot]
	if c.id == "" {
		if op == opCheckout {
			m.openCheckout(c, slot)
		}
		return
	}
	if c.removed {
		return
	}
	git := m.git.checkouts[c.path]
	switch op {
	case opSettleCheckout:
		if !c.finished.IsZero() {
			return
		}
		c.finished = m.now
	case opDirty:
		c.dirty = !c.dirty
		path := filepath.Join(c.path, "draft.txt")
		if c.dirty {
			m.must(os.WriteFile(path, []byte("uncommitted bytes"), 0o600))
		} else {
			m.must(os.Remove(path))
		}
		return
	case opLanding:
		if c.finished.IsZero() || !c.landedAt.IsZero() {
			return
		}
		c.landedAt = m.now
	case opAncestry:
		c.onTarget = !c.onTarget
		git.onTarget = !git.onTarget
		return
	default:
		return
	}
	_, err := m.broker.Ledger.Mutate(m.ctx, c.id, "fixture.checkout_changed", func(r *brokerstate.Record) error {
		switch op {
		case opSettleCheckout:
			r.State, r.FinishedAt = model.StateSuccess, m.now
		case opLanding:
			r.Landing = &brokerstate.Landing{State: model.LandingLanded, Target: "main", Repo: git.repo,
				Commit: git.head, DeliveryHead: git.head, At: m.now}
		}
		return nil
	})
	m.must(err)
}

func (m *brokerMachine) openCheckout(c *machineCheckout, slot int) {
	m.t.Helper()
	c.id = machineID('f', slot)
	c.path = m.broker.Ledger.WorktreePath(m.git.repo, c.id)
	m.makeDir(c.path)
	git := &machineGitCheckout{
		repo: m.git.repo, branch: resourcesvc.BranchName(c.id), head: fmt.Sprintf("%040x", slot+1),
	}
	m.git.checkouts[c.path] = git
	m.must(os.WriteFile(filepath.Join(c.path, "delivery.txt"), []byte(c.id), 0o600))
	m.must(m.broker.Ledger.Save(m.ctx, brokerstate.Record{
		Protocol:        brokerstate.Protocol,
		ID:              c.id,
		State:           model.StateBriefed,
		CreatedAt:       m.now,
		Title:           "fixture checkout",
		Assistant:       "claude",
		ProjectDir:      git.repo,
		Repository:      git.repo,
		Isolation:       brokerstate.IsolationWorktree,
		LeaseScope:      brokerstate.LeaseWorktree,
		ChildTerminalID: "%99",
		ChildBackend:    "tmux",
		Worktree:        &brokerstate.Worktree{Path: c.path, Repository: git.repo, Branch: git.branch, Base: strings.Repeat("a", 40), Head: git.head},
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{}},
	}, brokerstate.HashSecret(w1Secret), "fixture.checkout_opened"))
}

func (m *brokerMachine) reclaim(dry bool) {
	m.t.Helper()
	rep, err := m.broker.Maintenance.Reclaim(m.ctx, dry)
	m.must(err)
	decisions := map[string]resourcesvc.ReclaimDecision{}
	for _, d := range rep.Decisions {
		if d.Subject != resourcesvc.ReclaimWorktree {
			continue
		}
		if _, dup := decisions[d.Task]; dup {
			m.t.Fatalf("duplicate reclaim decision for %s", d.Task)
		}
		decisions[d.Task] = d
	}
	for i := range m.checkouts {
		c := &m.checkouts[i]
		got, ok := decisions[c.id]
		delete(decisions, c.id)
		if c.id == "" || c.removed {
			if ok {
				m.t.Fatalf("absent checkout was reconsidered: %+v", got)
			}
			continue
		}
		want := resourcesvc.ReclaimKept
		if c.eligible(m.now) {
			want = resourcesvc.ReclaimWouldRemove
			if !dry {
				want, c.removed = resourcesvc.ReclaimRemoved, true
			}
		}
		if got.Outcome != want || got.Path != c.path || (want != resourcesvc.ReclaimKept && got.Reason != resourcesvc.WhyLanded) {
			m.t.Fatalf("reclaim dry=%v decision %+v, want %s for model %+v", dry, got, want, c)
		}
	}
	if len(decisions) != 0 {
		m.t.Fatalf("reclaim touched unknown checkouts: %+v", decisions)
	}
}

func (m *brokerMachine) checkoutCount() int {
	n := 0
	for _, c := range m.checkouts {
		if c.id != "" {
			n++
		}
	}
	return n
}

func (m *brokerMachine) checkCheckouts() {
	m.t.Helper()
	if m.checkoutCount() == 0 {
		return
	}
	rows, err := m.broker.Maintenance.Reclaims(m.ctx)
	m.must(err)
	removed := map[string]bool{}
	for _, row := range rows {
		if row.Subject == resourcesvc.ReclaimWorktree {
			if row.Outcome != resourcesvc.ReclaimKept && row.Outcome != resourcesvc.ReclaimRemoved {
				m.t.Fatalf("unexpected durable reclaim decision %+v", row)
			}
			removed[row.Task] = row.Outcome == resourcesvc.ReclaimRemoved
		}
	}
	var removals int
	for _, c := range m.checkouts {
		if c.id == "" {
			continue
		}
		m.checkCheckout(c, removed[c.id])
		if c.removed {
			removals++
		}
	}
	var intents, commits int
	m.must(m.db.DB().Reader().QueryRowContext(m.ctx, `SELECT count(CASE WHEN kind = 'reclaim.worktree.removing' THEN 1 END),
		count(CASE WHEN kind = 'reclaim.worktree.removed' THEN 1 END) FROM events`).Scan(&intents, &commits))
	if intents != removals || commits != removals {
		m.t.Fatalf("worktree removal intents/receipts %d/%d, want %d each", intents, commits, removals)
	}
}

func (m *brokerMachine) checkCheckout(c machineCheckout, receipt bool) {
	m.t.Helper()
	r, _, err := m.broker.Ledger.Record(m.ctx, c.id)
	m.must(err)
	if r.State.Terminal() != !c.finished.IsZero() || !r.FinishedAt.Equal(c.finished) ||
		(r.Landing != nil && r.Landing.State == model.LandingLanded && r.Landing.At.Equal(c.landedAt)) != !c.landedAt.IsZero() {
		m.t.Fatalf("worktree task state=%s finished=%v landing=%+v, model=%+v", r.State, r.FinishedAt, r.Landing, c)
	}
	body, err := os.ReadFile(filepath.Join(c.path, "delivery.txt"))
	g := m.git.checkouts[c.path]
	if c.removed {
		if !errors.Is(err, os.ErrNotExist) || !receipt || g.removals != 1 {
			m.t.Fatalf("worktree %s removal has error %v, receipt %v, calls %d", c.id, err, receipt, g.removals)
		}
	} else if err != nil || string(body) != c.id || receipt || g.removals != 0 {
		m.t.Fatalf("protected worktree %s changed: err=%v, receipt=%v, calls=%d", c.id, err, receipt, g.removals)
	} else {
		draft, err := os.ReadFile(filepath.Join(c.path, "draft.txt"))
		if c.dirty && (err != nil || string(draft) != "uncommitted bytes") || !c.dirty && !errors.Is(err, os.ErrNotExist) {
			m.t.Fatalf("protected worktree %s draft=%q (%v), want dirty=%v", c.id, draft, err, c.dirty)
		}
	}
}

// Only the machine boundary is simulated: file existence and edit bytes are
// real, while the Git port answers the checkout, refs, and ancestry questions
// without launching Git for every sweep. Unsupported calls fail the fixture.
type machineGit struct {
	resourcesvc.GitPort
	repo      string
	checkouts map[string]*machineGitCheckout
}

type machineGitCheckout struct {
	repo     string
	branch   string
	head     string
	onTarget bool
	removals int
}

func (g *machineGit) Dirty(context.Context, string) (bool, bool) { return false, true }

func (g *machineGit) AddWorktree(_ context.Context, _, path, _, _ string) error {
	return os.Mkdir(path, 0o700)
}

func (g *machineGit) Toplevel(_ context.Context, path string) (string, error) {
	if c := g.checkouts[path]; c != nil {
		return c.repo, nil
	}
	return path, nil
}

func (g *machineGit) Worktrees(_ context.Context, repo string) ([]repository.WorktreeEntry, error) {
	out := []repository.WorktreeEntry{{Path: repo, Branch: "refs/heads/main"}}
	for path, c := range g.checkouts {
		if c.repo == repo && c.removals == 0 {
			out = append(out, repository.WorktreeEntry{Path: path, Head: c.head, Branch: "refs/heads/" + c.branch})
		}
	}
	return out, nil
}

func (g *machineGit) RefCommit(ctx context.Context, path, ref string) (string, error) {
	return g.ResolveCommit(ctx, path, ref)
}

func (g *machineGit) ResolveCommit(_ context.Context, path, ref string) (string, error) {
	if c := g.checkouts[path]; c != nil && ref == "HEAD" {
		return c.head, nil
	}
	for _, c := range g.checkouts {
		if path == c.repo && ref == "refs/heads/"+c.branch {
			return c.head, nil
		}
	}
	if ref == "HEAD" || ref == "refs/heads/main" {
		return strings.Repeat("b", 40), nil
	}
	return "", fmt.Errorf("unknown fixture ref %q", ref)
}

func (g *machineGit) BranchExists(ctx context.Context, path, branch string) (bool, bool) {
	_, err := g.ResolveCommit(ctx, path, "refs/heads/"+branch)
	return err == nil, true
}

func (g *machineGit) ReadBranchPresence(ctx context.Context, path string, branches []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, branch := range branches {
		out[branch], _ = g.BranchExists(ctx, path, branch)
	}
	return out, nil
}

func (g *machineGit) IsAncestor(_ context.Context, path, sha, target string) (bool, error) {
	for _, c := range g.checkouts {
		if c.repo == path && c.head == sha && (target == "refs/heads/main" || target == strings.Repeat("b", 40)) {
			return c.onTarget, nil
		}
	}
	return false, nil
}

func (g *machineGit) SnapshotCheckout(_ context.Context, path string) (repository.Snapshot, error) {
	c := g.checkouts[path]
	if c == nil {
		return repository.Snapshot{}, fmt.Errorf("unknown fixture checkout %s", path)
	}
	tree := "committed tree"
	_, err := os.Stat(filepath.Join(path, "draft.txt"))
	if err == nil {
		tree = "working tree"
	} else if !errors.Is(err, os.ErrNotExist) {
		return repository.Snapshot{}, err
	}
	return repository.Snapshot{Head: c.head, HeadTree: "committed tree", Tree: tree}, nil
}

func (g *machineGit) CleanForClose(ctx context.Context, path string) (bool, bool) {
	s, err := g.SnapshotCheckout(ctx, path)
	return !s.Dirty(), err == nil
}

func (g *machineGit) NestedRepository(string) (string, error)        { return "", nil }
func (g *machineGit) Filtered(context.Context, string) (bool, error) { return false, nil }
func (g *machineGit) PruneWorktrees(context.Context, string) error   { return nil }

func (g *machineGit) RemoveCleanWorktree(_ context.Context, repo, path string) error {
	c := g.checkouts[path]
	if c == nil || c.repo != repo {
		return fmt.Errorf("unexpected removal of %q from %q", path, repo)
	}
	c.removals++
	return os.RemoveAll(path)
}
