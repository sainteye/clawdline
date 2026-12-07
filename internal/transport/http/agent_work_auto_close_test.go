package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

const autoCloseTaskID = "40000000-0000-4000-8000-000000000005"

var autoCloseTaskSecret = strings.Repeat("5a", 32)

var autoCloseBranch = orchestrator.BranchName(autoCloseTaskID)

type autoClosePane struct {
	*pane
	attached bool
	unknown  bool
}

func (p autoClosePane) ForSession(context.Context, session.Session) (ports.Identity, bool) {
	return ports.Identity{}, false
}
func (p autoClosePane) LastActivity(context.Context, session.Session) session.Activity {
	return p.s.Activity
}

func (p autoClosePane) SessionAttached(context.Context, session.Session) (bool, bool) {
	return p.attached, !p.unknown
}

type autoCloseCloud struct{ watchedSession string }

func (c autoCloseCloud) Status() cloudtransport.Status { return cloudtransport.Status{Enabled: true} }
func (c autoCloseCloud) MayHaveSessionViewer(id string, _ time.Duration) bool {
	return c.watchedSession == id
}

func autoCloseGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func autoCloseFixture(t *testing.T) (*Server, *pane, string, string, string) {
	t.Helper()
	p := &pane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, Evidence: session.EvidenceScreen, ConversationID: "10000000-0000-4000-8000-000000000004", PID: os.Getpid()}}
	if ownrecords.ProcessStart(p.s.PID).IsZero() {
		t.Skip("no observable process start on this platform")
	}
	s := paneServer(t, p)
	autoCloseBind(s, autoClosePane{pane: p})
	dir := t.TempDir()
	autoCloseGit(t, dir, "init", "-b", "main")
	autoCloseGit(t, dir, "commit", "--allow-empty", "-m", "Base")
	repo, err := s.broker.Git.Toplevel(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	base := autoCloseGit(t, repo, "rev-parse", "HEAD")
	w := filepath.Join(s.broker.WorktreeRoot(), orchestrator.RepoSlug(repo), autoCloseTaskID)
	if err := os.MkdirAll(filepath.Dir(w), 0o700); err != nil {
		t.Fatal(err)
	}
	autoCloseGit(t, repo, "worktree", "add", "-b", autoCloseBranch, w, base)
	if err := os.WriteFile(filepath.Join(w, "work.txt"), []byte("delivered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	autoCloseGit(t, w, "add", "work.txt")
	autoCloseGit(t, w, "commit", "-m", "Delivery")
	p.s.CWD = w
	return s, p, repo, w, base
}

func autoCloseBind(s *Server, p autoClosePane) {
	s.cfg.Dir = s.broker.Dir
	s.broker.Git = git.New()
	s.broker.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return true }
	s.inventory.Terminals = []ports.TerminalHost{p}
	s.inventory.Identity = p
	s.terminals = s.inventory.Terminals
}

func autoCloseInsertTask(t *testing.T, s *Server, p *pane, repo, w, base string, edit func(*orchestrator.Record)) workAutoCloseCandidate {
	t.Helper()
	id := autoCloseTaskID
	head := autoCloseGit(t, w, "rev-parse", "HEAD")
	now := time.Now()
	r := orchestrator.Record{ID: id, State: orchestrator.StateSuccess, Assistant: "claude",
		CreatedAt: now, FinishedAt: now, ProjectDir: repo, Repository: repo,
		ChildTerminalID: p.s.ID, ChildConversationID: p.s.ConversationID, ChildBackend: "tmux",
		Result:         &taskdir.Result{Status: "success", Close: &session.ReportClose{Decision: "ready"}},
		AssistantOwner: &orchestrator.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{BotID: "fixture-bot"}}},
		Worktree:       &orchestrator.Worktree{Repository: repo, Path: w, Branch: autoCloseBranch, Head: head, Base: base},
		Landing: &orchestrator.Landing{State: orchestrator.LandingLanded, Target: "main", Commit: head,
			DeliveryHead: head, Repo: repo, At: now}}
	if edit != nil {
		edit(&r)
	}
	raw, _ := json.Marshal(r)
	if _, err := s.store.CreateBrokerTask(t.Context(), store.BrokerRow{ID: id, Project: repo, Repository: repo,
		Assistant: r.Assistant, State: string(r.State), Record: raw, CreatedAt: now, UpdatedAt: now,
		SecretHash: orchestrator.HashSecret(autoCloseTaskSecret)}, nil); err != nil {
		t.Fatal(err)
	}
	return workAutoCloseCandidate{id: id, terminal: p.s.ID, conversation: p.s.ConversationID, ready: now}
}

func autoCloseReason(t *testing.T, s *Server, kind, id string) string {
	t.Helper()
	e, err := s.store.LatestEvents(t.Context(), kind, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	var row struct{ Reason string }
	_ = json.Unmarshal(e[id].Payload, &row)
	return row.Reason
}

func TestWorkAutoCloseChecksLandingViewerAndReview(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		branch     string
		change     func(*testing.T, *Server, *pane, string)
		task       func(*orchestrator.Record)
		merge      bool
	}{
		{name: "landed", want: "landed_and_safe", merge: true},
		{name: "landed on project master", want: "landed_and_safe", branch: "master", merge: true,
			task: func(r *orchestrator.Record) { r.Landing.Target = "master" }},
		{name: "landed on integration branch only", want: "work_landing_pending",
			change: func(t *testing.T, _ *Server, _ *pane, path string) {
				autoCloseGit(t, path, "branch", "integration", "HEAD")
			}, task: func(r *orchestrator.Record) { r.Landing.Target = "integration" }},
		{name: "unlanded despite stale receipt", want: "work_commit_not_on_target"},
		{name: "dirty", want: "work_checkout_dirty", merge: true, change: func(t *testing.T, _ *Server, _ *pane, path string) {
			if err := os.WriteFile(filepath.Join(path, "draft.txt"), []byte("keep\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "local console", want: "console_viewer_present_or_unknown", merge: true, change: func(_ *testing.T, s *Server, p *pane, _ string) {
			s.workClose.view(p.s.ID, time.Now())
		}},
		{name: "cloud phone", want: "cloud_viewer_present_or_unknown", merge: true, change: func(t *testing.T, s *Server, p *pane, _ string) {
			cloudLines.Store(s.cfg.Dir, autoCloseCloud{watchedSession: p.s.ID})
			t.Cleanup(func() { cloudLines.Delete(s.cfg.Dir) })
		}},
		{name: "cloud phone viewing another Session", want: "landed_and_safe", merge: true, change: func(t *testing.T, s *Server, _ *pane, _ string) {
			cloudLines.Store(s.cfg.Dir, autoCloseCloud{watchedSession: "other-pane"})
			t.Cleanup(func() { cloudLines.Delete(s.cfg.Dir) })
		}},
		{name: "native attachment", want: "terminal_viewer_present_or_unknown", merge: true, change: func(_ *testing.T, s *Server, p *pane, _ string) {
			autoCloseBind(s, autoClosePane{pane: p, attached: true})
		}},
		{name: "native viewer unknown", want: "terminal_viewer_present_or_unknown", merge: true, change: func(_ *testing.T, s *Server, p *pane, _ string) {
			autoCloseBind(s, autoClosePane{pane: p, unknown: true})
		}},
		{name: "review pending", want: "work_review_pending", merge: true, change: func(_ *testing.T, s *Server, _ *pane, _ string) {
			s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return false }
		}},
		{name: "opted out", merge: true, task: func(r *orchestrator.Record) {
			off := false
			r.AssistantOwner.AutoClose = &off
		}},
		{name: "awaiting dispatcher", merge: true, task: func(r *orchestrator.Record) {
			r.State = orchestrator.StateBriefed
			r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, Pending: "correction"}
			r.Result.ReportRound = 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := autoCloseFixture(t)
			if tc.branch != "" {
				autoCloseGit(t, repo, "branch", "-m", tc.branch)
			}
			if tc.merge {
				autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
			}
			if tc.change != nil {
				tc.change(t, s, p, w)
			}
			autoCloseInsertTask(t, s, p, repo, w, base, tc.task)
			var notices []orchestrator.WorkCloseBlocked
			s.broker.AssistantBridge = &orchestrator.AssistantBridgeFuncs{
				OnWorkCloseBlocked: func(_ context.Context, d orchestrator.WorkCloseBlocked) error {
					notices = append(notices, d)
					return nil
				},
			}
			s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
			kind, calls := "session.auto_close_refused", 0
			if tc.want == "landed_and_safe" {
				kind, calls = "session.auto_closed", 1
			}
			if reason := autoCloseReason(t, s, kind, p.s.ID); reason != tc.want || p.closeCalls != calls {
				t.Fatalf("reason %q, close calls %d; want %q, %d", reason, p.closeCalls, tc.want, calls)
			}
			record, _, err := s.broker.Record(t.Context(), autoCloseTaskID)
			if err != nil {
				t.Fatal(err)
			}
			link := orchestrator.AssistantWorkSnapshotOf(record).Link
			switch tc.name {
			case "opted out":
				if link.CloseBlocker != "work_auto_close_disabled" {
					t.Fatalf("Bot report: %+v", link)
				}
			case "awaiting dispatcher":
				if link.CloseBlocker != "work_report_dispatcher_pending" {
					t.Fatalf("Bot report: %+v", link)
				}
			default:
				if calls == 0 {
					s.broker.Clock = func() time.Time { return time.Now().Add(time.Minute) }
					s.broker.RecoverEffects(t.Context())
					s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
					s.broker.RecoverEffects(t.Context())
					if len(notices) != 1 || notices[0].Code != tc.want {
						t.Fatalf("Bot notices: %+v, want one notice of %q", notices, tc.want)
					}
				}
			}
			if _, err := os.Stat(filepath.Join(w, "work.txt")); err != nil {
				t.Fatal("the close changed the checkout:", err)
			}
		})
	}
}

func TestWorkAutoCloseRestartsWithDurableEvidenceAndRejectsReplacement(t *testing.T) {
	s, p, repo, w, base := autoCloseFixture(t)
	autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
	autoCloseInsertTask(t, s, p, repo, w, base, nil)
	s.workAutoClosePass(t.Context(), time.Now(), false)
	if p.closeCalls != 0 {
		t.Fatal("the event-driven pass bypassed the report grace")
	}
	p.closeErr = errors.New("injected failure after the guarded close started")
	s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	if reason := autoCloseReason(t, s, "session.auto_close_started", p.s.ID); reason != "guarded" || p.closeCalls != 1 {
		t.Fatalf("interrupted attempt: %q, %d", reason, p.closeCalls)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(s.broker.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	restarted := &Server{store: reopened, broker: &orchestrator.Broker{
		Store: reopened, Dir: s.broker.Dir, Tasks: taskdir.New(s.broker.Dir),
	}}
	autoCloseBind(restarted, autoClosePane{pane: p})
	p.closeErr = nil
	original := p.s.ConversationID
	p.s.ConversationID = "a different user conversation"
	p.s.Activity = session.Activity{At: time.Now().Add(-workAutoCloseIdleLimit), Reason: session.ActivityRead}
	now := time.Now().Add(workAutoCloseIdleLimit)
	restarted.workAutoClosePass(t.Context(), now, true)
	if p.closeCalls != 1 {
		t.Fatal("restart closed a replacement conversation")
	}
	p.s.ConversationID = original
	restarted.workAutoClosePass(t.Context(), now, true)
	if reason := autoCloseReason(t, restarted, "session.auto_closed", p.s.ID); reason != "landed_and_safe" || p.closeCalls != 2 {
		t.Fatalf("resumed close: %q, %d", reason, p.closeCalls)
	}
	if _, err := os.Stat(filepath.Join(w, "work.txt")); err != nil {
		t.Fatal("work disappeared across restart:", err)
	}
}

func TestWorkAutoCloseRootNeedsCurrentReportAndLanding(t *testing.T) {
	s, p, repo, w, _ := autoCloseFixture(t)
	autoCloseGit(t, repo, "branch", "-m", "master")
	a := botRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000009")
	now := time.Now()
	if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
		var r orchestrator.RootAssignment
		if err := json.Unmarshal(o.Record, &r); err != nil {
			return nil, nil, err
		}
		r.ProjectDir = repo
		r.BriefedAt = ownrecords.ProcessStart(p.s.PID).Unix()
		r.BotOwner.DeliveredAt = now.Unix()
		o.Record, _ = json.Marshal(r)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	head := autoCloseGit(t, w, "rev-parse", "HEAD")
	s.workAutoClosePass(t.Context(), now, false)
	if p.closeCalls != 0 {
		t.Fatal("Root without a report closed")
	}
	proof := orchestrator.SessionDeliveryLanding{Commit: head, Checkout: w}
	if _, err := s.broker.ReportSessionDeliveryWithEvidence(t.Context(), p.s.ID, "Old report.", "", proof); err != nil {
		t.Fatal(err)
	}
	s.workAutoClosePass(t.Context(), now.Add(workAutoCloseIdleLimit), false)
	if p.closeCalls != 0 {
		t.Fatal("legacy Root report authorized a close")
	}
	if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), p.s.ID, "Finished.", "", proof, session.ReportClose{Decision: "ready"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.store.LatestEvents(t.Context(), eventSessionDelivered, []string{p.s.ID})
	if err != nil {
		t.Fatal(err)
	}
	var report workRootCloseReport
	if err := json.Unmarshal(events[p.s.ID].Payload, &report); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
		var assignment orchestrator.RootAssignment
		if err := json.Unmarshal(o.Record, &assignment); err != nil {
			return nil, nil, err
		}
		assignment.BotOwner.DeliveryID = report.ID
		assignment.BotOwner.DeliveryClose = report.Close
		assignment.BotOwner.DeliveredAt = report.At
		o.Record, _ = json.Marshal(assignment)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	now = time.Now().Add(workAutoCloseIdleLimit)
	s.workAutoClosePass(t.Context(), now, false)
	if reason := autoCloseReason(t, s, "session.auto_close_refused", p.s.ID); reason != "work_commit_not_on_target" {
		t.Fatalf("unlanded Root refusal: %q", reason)
	}
	autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
	s.workAutoClosePass(t.Context(), now, false)
	stored, err := s.broker.RootAssignmentByID(t.Context(), a.ID)
	if err != nil || stored.Closure == nil || !stored.Closure.Safe || stored.Closure.Forced || p.closeCalls != 1 {
		t.Fatalf("Root receipt %+v, closes %d, err %v", stored.Closure, p.closeCalls, err)
	}
}

func TestWorkAutoCloseSettlesOnlyAnIntegratedReviewedRound(t *testing.T) {
	s, p, repo, w, base := autoCloseFixture(t)
	c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
		r.State, r.Landing = orchestrator.StateBriefed, nil
		r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
		r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
	})
	s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	check := func() {
		t.Helper()
		r, _, err := s.broker.Record(t.Context(), c.id)
		if err != nil || r.State != orchestrator.StateBriefed || p.closeCalls != 0 {
			t.Fatalf("open review was settled: state %v, closes %d, error %v", r.State, p.closeCalls, err)
		}
	}
	check()
	autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return false }
	s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	check()
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return true }
	s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	r, _, err := s.broker.Record(t.Context(), c.id)
	if err != nil || r.Landing == nil || r.Landing.State != orchestrator.LandingLanded || p.closeCalls != 0 {
		t.Fatalf("landed review: state %v, landing %+v, closes %d, error %v", r.State, r.Landing, p.closeCalls, err)
	}
	s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
	if p.closeCalls != 1 {
		t.Fatal("settled reviewed Session was not subsequently closed")
	}
}

func TestWorkAutoCloseKeepsReportedReasonAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		close    *session.ReportClose
		didClose bool
	}{
		{name: "ready", close: &session.ReportClose{Decision: "ready"}, didClose: true},
		{name: "explicit keep", close: &session.ReportClose{Decision: "keep", Reason: "  The person asked me to stay.  "}},
		{name: "not stated"},
		{name: "keep until landing", close: &session.ReportClose{Decision: "keep", Reason: "Waiting for merge.", Until: "landing"}, didClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := autoCloseFixture(t)
			autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
			c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
				r.Result.Close = tc.close
				r.Result.Summary = "Delivered."
			})
			s.workAutoClosePass(t.Context(), c.ready.Add(workAutoCloseIdleLimit-time.Second), false)
			if p.closeCalls != 0 {
				t.Fatal("closed within grace")
			}
			if err := s.store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := store.Open(s.broker.Dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reopened.Close() })
			s = &Server{store: reopened, broker: &orchestrator.Broker{
				Store: reopened, Dir: s.broker.Dir, Tasks: taskdir.New(s.broker.Dir),
			}}
			autoCloseBind(s, autoClosePane{pane: p})
			record, _, err := s.broker.Record(t.Context(), c.id)
			if err != nil {
				t.Fatal(err)
			}
			got := orchestrator.AssistantWorkSnapshotOf(record)
			want := session.EffectiveReportClose(session.ReportClose{})
			if tc.close != nil {
				want = *tc.close
			}
			if got.Link.Close != want {
				t.Fatalf("durable decision = %+v, want %+v", got.Link.Close, want)
			}
			line := pa.WorkReportText(got.Link, got.Result, "en")
			if !strings.Contains(line, want.Reason) || want.Unstated && !strings.Contains(line, "did not state a decision") {
				t.Fatalf("Bot report = %q", line)
			}
			if !tc.didClose {
				own, _ := s.ownOverlayOf(t.Context(), []ownrecords.Live{liveOf(p.s)}, []orchestrator.Record{record}, nil, nil)
				if len(own.Tasks) != 1 || own.Tasks[0].ReportClose == nil || *own.Tasks[0].ReportClose != want {
					t.Fatalf("Session list decision = %+v", own)
				}
			}
			s.workAutoClosePass(t.Context(), c.ready.Add(workAutoCloseIdleLimit-time.Second), false)
			if p.closeCalls != 0 {
				t.Fatal("restart erased remaining grace")
			}
			s.workAutoClosePass(t.Context(), c.ready.Add(workAutoCloseIdleLimit), false)
			if (p.closeCalls == 1) != tc.didClose {
				t.Fatalf("close calls after grace: %d", p.closeCalls)
			}
		})
	}
}

func TestWorkAutoCloseGitCost(t *testing.T) {
	s, p, repo, w, base := autoCloseFixture(t)
	autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
	c := autoCloseInsertTask(t, s, p, repo, w, base, nil)
	p.closeErr = errors.New("keep fixture around for fallback measurement")
	p.s.Activity = session.Activity{At: c.ready.Add(-workAutoCloseIdleLimit), Reason: session.ActivityRead}
	for _, tc := range []struct {
		name           string
		now            time.Time
		view, fallback bool
	}{
		{name: "within report grace", now: c.ready},
		{name: "actively viewed", now: c.ready.Add(workAutoCloseIdleLimit), view: true},
		{name: "event-driven eligible", now: c.ready.Add(workAutoCloseIdleLimit)},
		{name: "fallback eligible", now: c.ready.Add(workAutoCloseIdleLimit + workAutoCloseSweepLimit), fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "git.jsonl")
			t.Setenv("GIT_TRACE2_EVENT", trace)
			if tc.view {
				s.workClose.view(p.s.ID, time.Now())
				defer func() { s.workClose.viewers = nil }()
			}
			start := time.Now()
			s.workAutoClosePass(t.Context(), tc.now, tc.fallback)
			elapsed := time.Since(start)
			body, err := os.ReadFile(trace)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			processes := strings.Count(string(body), `"event":"start"`)
			checks := strings.Count(string(body), `"merge-base","--is-ancestor"`)
			t.Logf("%d git processes, %d ancestry checks, %v", processes, checks, elapsed)
			if tc.now.Equal(c.ready) || tc.view {
				if checks != 0 {
					t.Fatal("a cheap filter reached Git ancestry checks")
				}
			} else if checks == 0 {
				t.Fatal("eligible pass never verified Git ancestry")
			}
		})
	}
}

func TestWorkAutoCloseReadOnlyRootClosesWithoutLandedCommit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		useWT     bool
		mutate    func(*testing.T, string)
		wantClose int
		wantCode  string
	}{
		{name: "clean no-change investigation closes", wantClose: 1, wantCode: "landed_and_safe"},
		{name: "dirty checkout stays open", mutate: func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, "uncommitted.txt"), []byte("keep\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, wantClose: 0, wantCode: "work_checkout_dirty"},
		{name: "unmerged worktree commit stays open", useWT: true, wantClose: 0, wantCode: "work_commit_not_on_target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, _ := autoCloseFixture(t)
			if tc.useWT {
				p.s.CWD = w
			} else {
				p.s.CWD = repo
			}
			a := botRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000011")
			if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
				var r orchestrator.RootAssignment
				if err := json.Unmarshal(o.Record, &r); err != nil {
					return nil, nil, err
				}
				r.ProjectDir = repo
				r.BriefedAt = ownrecords.ProcessStart(p.s.PID).Unix()
				o.Record, _ = json.Marshal(r)
				return &o, nil, nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), p.s.ID, "Investigated and confirmed duplicate; no code changes needed.", "", orchestrator.SessionDeliveryLanding{}, session.ReportClose{Decision: "ready"}); err != nil {
				t.Fatal(err)
			}
			events, err := s.store.LatestEvents(t.Context(), eventSessionDelivered, []string{p.s.ID})
			if err != nil {
				t.Fatal(err)
			}
			var report workRootCloseReport
			if err := json.Unmarshal(events[p.s.ID].Payload, &report); err != nil {
				t.Fatal(err)
			}
			if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
				var assignment orchestrator.RootAssignment
				if err := json.Unmarshal(o.Record, &assignment); err != nil {
					return nil, nil, err
				}
				assignment.BotOwner.DeliveryID = report.ID
				assignment.BotOwner.DeliveryClose = report.Close
				assignment.BotOwner.DeliveredAt = report.At
				o.Record, _ = json.Marshal(assignment)
				return &o, nil, nil
			}); err != nil {
				t.Fatal(err)
			}
			if tc.mutate != nil {
				tc.mutate(t, repo)
			}
			s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
			if p.closeCalls != tc.wantClose {
				t.Fatalf("close calls = %d, want %d", p.closeCalls, tc.wantClose)
			}
			kind := "session.auto_close_refused"
			if tc.wantClose == 1 {
				kind = "session.auto_closed"
			}
			if got := autoCloseReason(t, s, kind, p.s.ID); got != tc.wantCode {
				t.Fatalf("reason = %q, want %q", got, tc.wantCode)
			}
		})
	}
}

func TestWorkAutoCloseReadOnlyChildSettlesAndClosesWithoutCommits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*testing.T, string)
		wantClose int
		wantState orchestrator.State
	}{
		{name: "clean read-only child settles and auto-closes", wantClose: 1, wantState: orchestrator.StateSuccess},
		{name: "dirty read-only child stays open", mutate: func(t *testing.T, w string) {
			if err := os.WriteFile(filepath.Join(w, "notes.txt"), []byte("unsaved\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, wantClose: 0, wantState: orchestrator.StateBriefed},
		{name: "read-only child with unexpected commit stays open", mutate: func(t *testing.T, w string) {
			if err := os.WriteFile(filepath.Join(w, "oops.txt"), []byte("change\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			autoCloseGit(t, w, "add", "oops.txt")
			autoCloseGit(t, w, "commit", "-m", "Unexpected write")
		}, wantClose: 0, wantState: orchestrator.StateBriefed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := autoCloseFixture(t)
			// Reset the fixture worktree back to base so it represents a clean read-only task.
			autoCloseGit(t, w, "reset", "--hard", base)
			c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
				r.State, r.Landing = orchestrator.StateBriefed, nil
				r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
				r.Worktree.Head = base
				r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
				r.Result.ReportRound = 1
			})
			if tc.mutate != nil {
				tc.mutate(t, w)
			}
			now := time.Now().Add(workAutoCloseIdleLimit)
			s.workAutoClosePass(t.Context(), now, false)
			r, _, err := s.broker.Record(t.Context(), c.id)
			if err != nil || r.State != tc.wantState {
				t.Fatalf("after review settle: state=%v (want %v), landing=%+v, err=%v", r.State, tc.wantState, r.Landing, err)
			}
			if tc.wantClose == 0 {
				if p.closeCalls != 0 {
					t.Fatalf("unsafe read-only child closed: %d", p.closeCalls)
				}
				return
			}
			if r.Landing == nil || r.Landing.State != orchestrator.LandingNothingToLand {
				t.Fatalf("expected nothing_to_land, got %+v", r.Landing)
			}
			if p.closeCalls != 1 {
				t.Fatalf("read-only child was not closed immediately after nothing_to_land: %d", p.closeCalls)
			}
			if got := autoCloseReason(t, s, "session.auto_closed", p.s.ID); got != "landed_and_safe" {
				t.Fatalf("close reason = %q, want landed_and_safe", got)
			}
		})
	}
}

func TestWorkAutoCloseReadOnlyChildWaitsForReviewThenClosesWithoutBlocker(t *testing.T) {
	s, p, repo, w, base := autoCloseFixture(t)
	autoCloseGit(t, w, "reset", "--hard", base)
	reviewDone := false
	s.workClose.reviewSettled = func(context.Context, pa.WorkLink, bool) bool { return reviewDone }
	c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
		r.State, r.Landing = orchestrator.StateBriefed, nil
		r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
		r.Worktree.Head = base
		r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
		r.Result.Close = &session.ReportClose{Decision: "ready"}
	})
	rec, _, err := s.broker.Record(t.Context(), c.id)
	if err != nil {
		t.Fatal(err)
	}
	if blocker := orchestrator.WorkAutoCloseChildBlocker(rec); blocker != "" {
		t.Fatalf("read-only ready auto_close child blocker = %q, want empty", blocker)
	}
	now := time.Now().Add(workAutoCloseIdleLimit)
	// While the dispatcher's review turn is still in progress, wait quietly
	// without closing and without posting an automatic-close-blocked notice.
	s.workAutoClosePass(t.Context(), now, false)
	if p.closeCalls != 0 {
		t.Fatalf("closed before review turn settled: %d", p.closeCalls)
	}
	if got := autoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "" {
		t.Fatalf("unexpected refusal while review pending: %q", got)
	}
	// Once the review turn finishes, the next pass settles nothing_to_land and
	// closes the clean read-only Session immediately.
	reviewDone = true
	s.workAutoClosePass(t.Context(), now.Add(time.Second), false)
	rec, _, err = s.broker.Record(t.Context(), c.id)
	if err != nil || rec.State != orchestrator.StateSuccess || rec.Landing == nil || rec.Landing.State != orchestrator.LandingNothingToLand {
		t.Fatalf("after review finished: state=%v landing=%+v err=%v", rec.State, rec.Landing, err)
	}
	if p.closeCalls != 1 {
		t.Fatalf("close calls after review finished = %d, want 1", p.closeCalls)
	}
}

func TestBotCloseChildAuditsAndClosesLandedOrNoChangeSession(t *testing.T) {
	for _, tc := range []struct {
		name      string
		merge     bool
		resetBase bool
		closeDec  *session.ReportClose
		wantClose int
	}{
		{name: "landed child closes even when report omitted close decision", merge: true, closeDec: nil, wantClose: 1},
		{name: "no-change child with ready decision closes as nothing_to_land", resetBase: true, closeDec: &session.ReportClose{Decision: "ready"}, wantClose: 1},
		{name: "unmerged child keeps Session open", merge: false, closeDec: &session.ReportClose{Decision: "ready"}, wantClose: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := autoCloseFixture(t)
			s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnCloseBotChild: s.closeBotChild}
			if tc.resetBase {
				autoCloseGit(t, w, "reset", "--hard", base)
			}
			if tc.merge {
				autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
			}
			key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
			scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
			fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
			auth, err := orchestrator.NewAssistantAuthority(orchestrator.AssistantAuthorityOptions{
				Current: func(context.Context, pa.BotKey) (orchestrator.AssistantCurrent, error) {
					return orchestrator.AssistantCurrent{
						Fence:        fence,
						Source:       pa.SourceStatus{MachineID: "m", State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
						Feature:      pa.FeatureState{Enabled: true},
						Project:      pa.ProjectResolution{Scope: scope, Directory: repo, Current: true, Available: true},
						ActiveTurnID: "turn", DispatchAllowed: true, Assistant: "claude",
					}, nil
				},
				Clock: time.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
			s.broker.AssistantAuthority = auth
			actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
				r.State, r.Landing = orchestrator.StateBriefed, nil
				r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
				r.AssistantOwner = &orchestrator.AssistantOwner{Fence: fence}
				r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
				r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: tc.closeDec}
				if tc.resetBase {
					r.Worktree.Head = base
				}
			})
			_, err = s.broker.AssistantCloseWork(t.Context(), actor, c.id, 1)
			if tc.wantClose == 0 {
				var refusal *pa.Failure
				if !errors.As(err, &refusal) || refusal.Code != pa.ReadOnly || refusal.Field != "work_commit_not_on_target" {
					t.Fatalf("close refusal = %v, want unlanded commit", err)
				}
			} else if err != nil {
				t.Fatalf("AssistantCloseWork: %v", err)
			}
			if p.closeCalls != tc.wantClose {
				t.Fatalf("close calls = %d, want %d", p.closeCalls, tc.wantClose)
			}
			if tc.wantClose == 1 {
				if got := autoCloseReason(t, s, "session.bot_closed", p.s.ID); got != "dispatcher_closed_safe" {
					t.Fatalf("close reason = %q, want dispatcher_closed_safe", got)
				}
			}
		})
	}
}

type autoCloseProbingCloud struct {
	mu         sync.Mutex
	watching   bool
	afterProbe bool
	probeCalls int
	probedID   string
}

func (c *autoCloseProbingCloud) Status() cloudtransport.Status {
	return cloudtransport.Status{Enabled: true}
}

func (c *autoCloseProbingCloud) MayHaveSessionViewer(_ string, _ time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watching
}

func (c *autoCloseProbingCloud) ProbeSessionViewer(_ context.Context, id string, _ time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probeCalls++
	c.probedID = id
	c.watching = c.afterProbe
}

func TestWorkAutoCloseProbesStaleCloudViewerBeforeClosing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		afterProbe bool
		viaBot     bool
		wantClose  int
	}{
		{name: "auto-close probes stale receipt and closes when unwatched", afterProbe: false, wantClose: 1},
		{name: "auto-close probes stale receipt and keeps open when watched", afterProbe: true, wantClose: 0},
		{name: "bot close probes stale receipt and closes when unwatched", afterProbe: false, viaBot: true, wantClose: 1},
		{name: "bot close probes stale receipt and keeps open when watched", afterProbe: true, viaBot: true, wantClose: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := autoCloseFixture(t)
			s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnCloseBotChild: s.closeBotChild}
			autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
			cloud := &autoCloseProbingCloud{watching: true, afterProbe: tc.afterProbe}
			cloudLines.Store(s.cfg.Dir, cloud)
			t.Cleanup(func() { cloudLines.Delete(s.cfg.Dir) })
			if tc.viaBot {
				key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
				scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
				fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
				auth, err := orchestrator.NewAssistantAuthority(orchestrator.AssistantAuthorityOptions{
					Current: func(context.Context, pa.BotKey) (orchestrator.AssistantCurrent, error) {
						return orchestrator.AssistantCurrent{
							Fence:        fence,
							Source:       pa.SourceStatus{MachineID: "m", State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
							Feature:      pa.FeatureState{Enabled: true},
							Project:      pa.ProjectResolution{Scope: scope, Directory: repo, Current: true, Available: true},
							ActiveTurnID: "turn", DispatchAllowed: true, Assistant: "claude",
						}, nil
					},
					Clock: time.Now,
				})
				if err != nil {
					t.Fatal(err)
				}
				s.broker.AssistantAuthority = auth
				actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
					r.State, r.Landing = orchestrator.StateBriefed, nil
					r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
					r.AssistantOwner = &orchestrator.AssistantOwner{Fence: fence}
					r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
					r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: &session.ReportClose{Decision: "ready"}}
				})
				_, err = s.broker.AssistantCloseWork(t.Context(), actor, c.id, 1)
				if tc.wantClose == 0 {
					var refusal *pa.Failure
					if !errors.As(err, &refusal) || refusal.Field != "cloud_viewer_present_or_unknown" {
						t.Fatalf("close refusal = %v, want active viewer", err)
					}
				} else if err != nil {
					t.Fatalf("AssistantCloseWork: %v", err)
				}
			} else {
				autoCloseInsertTask(t, s, p, repo, w, base, nil)
				s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
			}
			if cloud.probeCalls == 0 || cloud.probedID != p.s.ID {
				t.Fatalf("probeCalls=%d probedID=%q, want >=1 for %q", cloud.probeCalls, cloud.probedID, p.s.ID)
			}
			if p.closeCalls != tc.wantClose {
				t.Fatalf("closeCalls=%d, want %d", p.closeCalls, tc.wantClose)
			}
		})
	}
}

func TestWorkAutoCloseClosesCleanedUpLandedAndReadOnlyChildren(t *testing.T) {
	t.Run("landed child closes after worktree and branch are removed", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
		autoCloseInsertTask(t, s, p, repo, w, base, nil)
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-d", autoCloseBranch)
		s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up landed child was not closed: %d (refusal=%q)", p.closeCalls, autoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
		if got := autoCloseReason(t, s, "session.auto_closed", p.s.ID); got != "landed_and_safe" {
			t.Fatalf("close reason = %q, want landed_and_safe", got)
		}
	})

	t.Run("nothing_to_land child closes after worktree and branch are removed", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		autoCloseGit(t, w, "reset", "--hard", base)
		autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
			r.Worktree.Head = base
			r.Landing = &orchestrator.Landing{State: orchestrator.LandingNothingToLand, At: r.FinishedAt}
		})
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-d", autoCloseBranch)
		s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up nothing_to_land child was not closed: %d (refusal=%q)", p.closeCalls, autoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
	})

	t.Run("landed child whose commit is no longer on main stays open after branch removal", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
		autoCloseInsertTask(t, s, p, repo, w, base, nil)
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-d", autoCloseBranch)
		autoCloseGit(t, repo, "reset", "--hard", base)
		s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
		if p.closeCalls != 0 {
			t.Fatalf("unmerged commit closed: %d", p.closeCalls)
		}
		if got := autoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "work_commit_not_on_target" {
			t.Fatalf("refusal = %q, want work_commit_not_on_target", got)
		}
	})

	t.Run("awaiting_dispatcher child merged and cleaned up settles review, records landed, and closes", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
			r.State, r.Landing = orchestrator.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result.ReportRound = 1
		})
		autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-d", autoCloseBranch)
		now := time.Now().Add(workAutoCloseIdleLimit)
		s.workAutoClosePass(t.Context(), now, false)
		r, _, err := s.broker.Record(t.Context(), c.id)
		if err != nil || r.State != orchestrator.StateSuccess || r.Landing == nil || r.Landing.State != orchestrator.LandingLanded {
			t.Fatalf("after review settle: state=%v landing=%+v err=%v", r.State, r.Landing, err)
		}
		if got := autoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "" {
			t.Fatalf("unexpected refusal during landing grace: %q", got)
		}
		s.workAutoClosePass(t.Context(), r.Landing.At.Add(workAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up settled child did not close after grace: %d (refusal=%q)", p.closeCalls, autoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
	})

	t.Run("awaiting_dispatcher child with deleted branch but unmerged commit stays open", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
			r.State, r.Landing = orchestrator.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result.ReportRound = 1
		})
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-D", autoCloseBranch)
		s.workAutoClosePass(t.Context(), time.Now().Add(workAutoCloseIdleLimit), false)
		r, _, err := s.broker.Record(t.Context(), c.id)
		if err != nil || r.State != orchestrator.StateBriefed {
			t.Fatalf("unmerged deleted-branch child changed state: state=%v err=%v", r.State, err)
		}
		if p.closeCalls != 0 {
			t.Fatalf("unmerged deleted-branch child closed: %d", p.closeCalls)
		}
		if got := autoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "work_commit_not_on_target" {
			t.Fatalf("refusal = %q, want work_commit_not_on_target", got)
		}
	})

	t.Run("bot close after merging and removing worktree and branch records landed and closes", func(t *testing.T) {
		s, p, repo, w, base := autoCloseFixture(t)
		s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnCloseBotChild: s.closeBotChild}
		key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
		scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
		fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
		auth, err := orchestrator.NewAssistantAuthority(orchestrator.AssistantAuthorityOptions{
			Current: func(context.Context, pa.BotKey) (orchestrator.AssistantCurrent, error) {
				return orchestrator.AssistantCurrent{
					Fence:        fence,
					Source:       pa.SourceStatus{MachineID: "m", State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
					Feature:      pa.FeatureState{Enabled: true},
					Project:      pa.ProjectResolution{Scope: scope, Directory: repo, Current: true, Available: true},
					ActiveTurnID: "turn", DispatchAllowed: true, Assistant: "claude",
				}, nil
			},
			Clock: time.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		s.broker.AssistantAuthority = auth
		actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
			r.State, r.Landing = orchestrator.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &orchestrator.AssistantOwner{Fence: fence}
			r.AssistantReview = &orchestrator.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: &session.ReportClose{Decision: "ready"}}
		})
		autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
		autoCloseGit(t, repo, "worktree", "remove", w)
		autoCloseGit(t, repo, "branch", "-d", autoCloseBranch)
		if _, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 1); err != nil {
			t.Fatalf("AssistantCloseWork: %v", err)
		}
		r, _, err := s.broker.Record(t.Context(), c.id)
		if err != nil || r.Landing == nil || r.Landing.State != orchestrator.LandingLanded {
			t.Fatalf("after bot close: landing=%+v err=%v", r.Landing, err)
		}
		if p.closeCalls != 1 {
			t.Fatalf("bot close calls = %d, want 1", p.closeCalls)
		}
	})
}

func TestAmendedLandedChildCanCloseAfterItsReply(t *testing.T) {
	s, p, repo, w, base := autoCloseFixture(t)
	autoCloseGit(t, repo, "merge", "--ff-only", autoCloseBranch)
	fence := pa.Fence{
		Key: pa.BotKey{MachineID: "m", BotID: "fixture-bot"}, ConversationID: "chat", BindingID: "bind", Generation: 1,
		Project: pa.ProjectScope{MachineID: "m", ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject},
	}
	actor := explicitCloseActor(t, s, repo, fence)
	s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnCloseBotChild: s.closeBotChild}
	c := autoCloseInsertTask(t, s, p, repo, w, base, func(r *orchestrator.Record) {
		disabled := false
		r.AssistantOwner = &orchestrator.AssistantOwner{Fence: fence, AutoClose: &disabled}
		r.AssistantReview = &orchestrator.AssistantReview{Round: 1, EndReason: "timed_out", ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
		r.Result.Close = &session.ReportClose{Decision: "keep", Reason: "Waiting for the dispatcher."}
	})
	p.s.State, p.screen = session.StateWorking, "✻ Working…"
	amend := func() {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/orchestrator/tasks/"+c.id+"/complete?mode=close_amendment",
			strings.NewReader(`{"close":{"decision":"ready"},"input_revision":0}`))
		req.Header.Set(orchestrator.HeaderTaskSecret, autoCloseTaskSecret)
		req.Header.Set("Idempotency-Key", "fixture-close")
		resp := httptest.NewRecorder()
		orchestratorTestHandler(t, s, "/v1/orchestrator/tasks/")(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("amendment returned %d %s", resp.Code, resp.Body.String())
		}
	}
	amend()
	link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
	if err != nil || !link.CloseScheduled || link.ReportRound != 1 || link.State != pa.WorkLanded || p.closeCalls != 0 {
		t.Fatalf("close during final reply = %+v %v, closes %d", link, err, p.closeCalls)
	}
	amend()
	p.s.State, p.screen = session.StateIdle, ""
	s.workAutoClosePass(t.Context(), time.Now(), false)
	record, _, err := s.broker.Record(t.Context(), c.id)
	if err != nil || record.ChildCloseScheduled() || p.closeCalls != 1 {
		t.Fatalf("queued child close did not complete: pending %t, closes %d, err %v", record.ChildCloseScheduled(), p.closeCalls, err)
	}
}
