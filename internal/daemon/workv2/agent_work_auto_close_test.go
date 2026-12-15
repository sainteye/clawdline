package workv2

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

const sweepTaskID = "40000000-0000-4000-8000-000000000005"

type closeSweepTerminal struct {
	ports.TerminalHost
	row    session.Session
	closed int
}

func (p *closeSweepTerminal) Name() string { return string(p.row.Backend) }

func (p *closeSweepTerminal) Close(context.Context, session.Session) error {
	p.closed++
	return nil
}

func newCloseSweepFixture(t *testing.T) (*routeFixture, *closeSweepTerminal, string, string, string) {
	t.Helper()
	f, pane := newRouteFixture(t, session.StateIdle)
	p := &closeSweepTerminal{row: pane.s}
	p.row.PID = os.Getpid()
	p.row.ExpectedStart = ownrecords.ProcessStart(p.row.PID)
	if p.row.ExpectedStart.IsZero() {
		t.Skip("no observable process start on this platform")
	}
	p.row.Assistant = session.AssistantClaude
	f.broker.Ledger.Resources.Git = git.New()
	f.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.row} }
	f.runtime.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sessions: []session.Session{p.row}}
	}
	f.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return true }
	f.runtime.Close.AuditClose = func(context.Context, string, string) (daemonports.WorkCloseAudit, string) {
		return daemonports.WorkCloseAudit{Target: p.row, Version: "pinned", State: string(contract.CloseabilityStateSafe)}, ""
	}
	actions := app.Actions{
		Reading:   app.NewInventoryReading(f.runtime.Reading, time.Nanosecond),
		Terminals: []ports.TerminalHost{p},
		Owed:      func(context.Context) ([]task.Obligation, error) { return nil, nil },
	}
	f.runtime.Close.CloseAudited = func(ctx context.Context, _ string, row session.Session) (session.Session, error) {
		return actions.CloseAudited(ctx, row)
	}

	f.runtime.Close.RecordAuditedRootClosure = func(context.Context, daemonports.WorkCloseAudit, session.Session, string) error { return nil }
	f.runtime.Close.RecordCloseEvent = func(context.Context, string, string, map[string]any) {}
	f.runtime.Close.RefreshWorkAutoCloseViewer = func(context.Context, session.Session, time.Duration) {}
	f.runtime.Close.ExternalViewerRefusal = func(context.Context, session.Session, time.Duration) string { return "" }
	repo := pane.s.CWD
	sweepGit(t, repo, "init", "-b", "main")
	sweepGit(t, repo, "commit", "--allow-empty", "-m", "Base")
	base := sweepGit(t, repo, "rev-parse", "HEAD")
	w := filepath.Join(f.broker.Ledger.WorktreeRoot(), resourcesvc.RepoSlug(repo), sweepTaskID)
	if err := os.MkdirAll(filepath.Dir(w), 0o700); err != nil {
		t.Fatal(err)
	}
	sweepGit(t, repo, "worktree", "add", "-b", resourcesvc.BranchName(sweepTaskID), w, base)
	if err := os.WriteFile(filepath.Join(w, "work.txt"), []byte("delivered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sweepGit(t, w, "add", "work.txt")
	sweepGit(t, w, "commit", "-m", "Delivery")
	p.row.CWD = w
	return f, p, repo, w, base
}

func seedSweepTask(t *testing.T, f *routeFixture, p *closeSweepTerminal, repo, w, base string, edit func(*brokerstate.Record)) {
	t.Helper()
	head := sweepGit(t, w, "rev-parse", "HEAD")
	now := time.Now()
	r := brokerstate.Record{
		ID:                  sweepTaskID,
		State:               model.StateSuccess,
		Assistant:           "claude",
		CreatedAt:           now,
		FinishedAt:          now,
		ProjectDir:          repo,
		Repository:          repo,
		ChildTerminalID:     p.row.ID,
		ChildConversationID: p.row.ConversationID,
		ChildBackend:        "tmux",
		Result:              &taskdir.Result{Status: "success", Close: &session.ReportClose{Decision: "ready"}},
		Worktree:            &brokerstate.Worktree{Repository: repo, Path: w, Branch: resourcesvc.BranchName(sweepTaskID), Head: head, Base: base},
		RecordOwnership:     brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{BotID: "fixture-bot"}}}},
	}
	edit(&r)
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Tasks.Broker.CreateBrokerTask(t.Context(), ledger.BrokerRow{ID: r.ID, Project: repo, Repository: repo,
		Assistant: r.Assistant, State: string(r.State), Record: raw, CreatedAt: now, UpdatedAt: now,
		SecretHash: brokerstate.HashSecret("fixture")}, nil); err != nil {
		t.Fatal(err)
	}
}

func sweepGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestWorkAutoCloseSettlesOnlyAnIntegratedReviewedRound(t *testing.T) {
	s, p, repo, w, base := newCloseSweepFixture(t)
	seedSweepTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
		r.State, r.Landing = model.StateBriefed, nil
		r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
		r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
	})
	s.SweepAutoClose(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	check := func() {
		t.Helper()
		r, _, err := s.broker.Ledger.Record(t.Context(), sweepTaskID)
		if err != nil || r.State != model.StateBriefed || p.closed != 0 {
			t.Fatalf("open review was settled: state %v, closes %d, error %v", r.State, p.closed, err)
		}
	}
	check()
	sweepGit(t, repo, "merge", "--ff-only", resourcesvc.BranchName(sweepTaskID))
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return false }
	s.SweepAutoClose(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	check()
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return true }
	s.SweepAutoClose(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	r, _, err := s.broker.Ledger.Record(t.Context(), sweepTaskID)
	if err != nil || r.Landing == nil || r.Landing.State != model.LandingLanded || p.closed != 0 {
		t.Fatalf("landed review: state %v, landing %+v, closes %d, error %v", r.State, r.Landing, p.closed, err)
	}
	s.SweepAutoClose(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	if p.closed != 1 {
		t.Fatal("settled reviewed Session was not subsequently closed")
	}
}

func TestWorkAutoCloseBoundsUnknownViewerWithoutIgnoringPresentViewer(t *testing.T) {
	f, p, repo, w, base := newCloseSweepFixture(t)
	sweepGit(t, repo, "merge", "--ff-only", resourcesvc.BranchName(sweepTaskID))
	seedSweepTask(t, f, p, repo, w, base, func(r *brokerstate.Record) {
		r.Landing = &brokerstate.Landing{State: model.LandingLanded, Target: "main", Repo: repo, DeliveryHead: r.Worktree.Head, Commit: r.Worktree.Head, At: r.FinishedAt}
	})
	refusal := "terminal_viewer_unknown"
	f.runtime.Close.ExternalViewerRefusal = func(context.Context, session.Session, time.Duration) string { return refusal }
	now := time.Now()
	f.SweepAutoClose(t.Context(), now.Add(workAutoCloseIdleLimit), false)
	if p.closed != 0 {
		t.Fatal("closed before giving the unknown viewer time to be observed")
	}
	refusal = "terminal_viewer_present"
	f.SweepAutoClose(t.Context(), now.Add(workAutoCloseIdleLimit+2*workAutoCloseViewLeaseLimit), false)
	if p.closed != 0 {
		t.Fatal("closed with confirmed native viewer")
	}
	refusal = "terminal_viewer_unknown"
	f.SweepAutoClose(t.Context(), now.Add(workAutoCloseIdleLimit+2*workAutoCloseViewLeaseLimit), false)
	if p.closed != 1 {
		t.Fatal("indefinite viewer uncertainty kept completed work open")
	}
}
