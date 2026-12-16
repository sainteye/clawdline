package daemon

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
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	"github.com/sainteye/clawdline/internal/daemon/cloudwiring"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const intSessAutoCloseTaskID = "40000000-0000-4000-8000-000000000005"

var intSessAutoCloseTaskSecret = strings.Repeat("5a", 32)

var intSessAutoCloseBranch = resourcesvc.BranchName(intSessAutoCloseTaskID)

type intSessAutoClosePane struct {
	*intSessPane
	attached bool
	unknown  bool
}

func (p intSessAutoClosePane) ForSession(context.Context, session.Session) (ports.Identity, bool) {
	return ports.Identity{}, false
}
func (p intSessAutoClosePane) LastActivity(context.Context, session.Session) session.Activity {
	return p.s.Activity
}

func (p intSessAutoClosePane) SessionAttached(context.Context, session.Session) (bool, bool) {
	return p.attached, !p.unknown
}

type intSessAutoCloseCloud struct{ watchedSession string }

func (c intSessAutoCloseCloud) TaskListChanged() {}
func (c intSessAutoCloseCloud) TaskListReading() capacity.Reading {
	return capacity.Reading{Known: true}
}
func (c intSessAutoCloseCloud) SessionViewer(id string, _ time.Duration) (bool, bool) {
	return c.watchedSession == id, true
}
func (c intSessAutoCloseCloud) ProbeSessionViewer(context.Context, string, time.Duration) {}

func intSessAutoCloseGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func intSessAutoCloseFixture(t *testing.T, initArgs ...string) (*Server, *intSessPane, string, string, string) {
	t.Helper()
	p := &intSessPane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, Evidence: session.EvidenceScreen, ConversationID: "10000000-0000-4000-8000-000000000004", PID: os.Getpid()}}
	if ownrecords.ProcessStart(p.s.PID).IsZero() {
		t.Skip("no observable process start on this platform")
	}
	s := intSessPaneServer(t, p)
	intSessAutoCloseBind(s, intSessAutoClosePane{intSessPane: p})
	dir := t.TempDir()
	intSessAutoCloseGit(t, dir, append([]string{"init", "-b", "main"}, initArgs...)...)
	intSessAutoCloseGit(t, dir, "commit", "--allow-empty", "-m", "Base")
	repo, err := s.broker.Ledger.Resources.Git.Toplevel(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	base := intSessAutoCloseGit(t, repo, "rev-parse", "HEAD")
	w := filepath.Join(s.broker.Ledger.WorktreeRoot(), resourcesvc.RepoSlug(repo), intSessAutoCloseTaskID)
	if err := os.MkdirAll(filepath.Dir(w), 0o700); err != nil {
		t.Fatal(err)
	}
	intSessAutoCloseGit(t, repo, "worktree", "add", "-b", intSessAutoCloseBranch, w, base)
	if err := os.WriteFile(filepath.Join(w, "work.txt"), []byte("delivered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	intSessAutoCloseGit(t, w, "add", "work.txt")
	intSessAutoCloseGit(t, w, "commit", "-m", "Delivery")
	p.s.CWD = w
	return s, p, repo, w, base
}

func intSessAutoCloseBind(s *Server, p intSessAutoClosePane) {
	s.cfg.Dir = s.broker.Ledger.Dir
	s.broker.Ledger.Resources.Git = git.New()
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	intSessSetWorkSweep(s, func(context.Context, pa.WorkLink, bool) bool { return true })
	s.Inventory().Terminals = []ports.TerminalHost{p}
	s.Inventory().Identity = p

}

type intSessSeededCloseTask struct {
	id    string
	ready time.Time
}

func intSessAutoCloseInsertTask(t *testing.T, s *Server, p *intSessPane, repo, w, base string, edit func(*brokerstate.Record)) intSessSeededCloseTask {
	t.Helper()
	id := intSessAutoCloseTaskID
	head := intSessAutoCloseGit(t, w, "rev-parse", "HEAD")
	now := time.Now()
	r := brokerstate.Record{
		ID:                  id,
		State:               model.StateSuccess,
		Assistant:           "claude",
		CreatedAt:           now,
		FinishedAt:          now,
		ProjectDir:          repo,
		Repository:          repo,
		ChildTerminalID:     p.s.ID,
		ChildConversationID: p.s.ConversationID,
		ChildBackend:        "tmux",
		Result:              &taskdir.Result{Status: "success", Close: &session.ReportClose{Decision: "ready"}},
		Worktree:            &brokerstate.Worktree{Repository: repo, Path: w, Branch: intSessAutoCloseBranch, Head: head, Base: base},
		Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main", Commit: head,
			DeliveryHead: head, Repo: repo, At: now},
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{BotID: "fixture-bot"}}}},
	}
	if edit != nil {
		edit(&r)
	}
	raw, _ := json.Marshal(r)
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(t.Context(), ledger.BrokerRow{ID: id, Project: repo, Repository: repo,
		Assistant: r.Assistant, State: string(r.State), Record: raw, CreatedAt: now, UpdatedAt: now,
		SecretHash: brokerstate.HashSecret(intSessAutoCloseTaskSecret)}, nil); err != nil {
		t.Fatal(err)
	}
	return intSessSeededCloseTask{id: id, ready: now}
}

func intSessAutoCloseReason(t *testing.T, s *Server, kind, id string) string {
	t.Helper()
	e, err := s.store.LatestEvents(t.Context(), kind, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	var row struct{ Reason string }
	_ = json.Unmarshal(e[id].Payload, &row)
	return row.Reason
}

func TestIntSessWorkAutoCloseChecksLandingViewerAndReview(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		branch     string
		change     func(*testing.T, *Server, *intSessPane, string)
		task       func(*brokerstate.Record)
		merge      bool
	}{
		{name: "landed", want: "landed_and_safe", merge: true},
		{name: "landed on project master", want: "landed_and_safe", branch: "master", merge: true,
			task: func(r *brokerstate.Record) { r.Landing.Target = "master" }},
		{name: "landed on integration branch only", want: "work_landing_pending",
			change: func(t *testing.T, _ *Server, _ *intSessPane, path string) {
				intSessAutoCloseGit(t, path, "branch", "integration", "HEAD")
			}, task: func(r *brokerstate.Record) { r.Landing.Target = "integration" }},
		{name: "unlanded despite stale receipt", want: "work_commit_not_on_target"},
		{name: "dirty", want: "work_checkout_dirty", merge: true, change: func(t *testing.T, _ *Server, _ *intSessPane, path string) {
			if err := os.WriteFile(filepath.Join(path, "draft.txt"), []byte("keep\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "local console", want: "console_viewer_present", merge: true, change: func(_ *testing.T, s *Server, p *intSessPane, _ string) {
			viewWorkSession(s, p.s.ID, time.Now().Add(intSessWorkAutoCloseIdleLimit))
		}},
		{name: "cloud disabled real link", want: "landed_and_safe", merge: true, change: func(t *testing.T, s *Server, _ *intSessPane, _ string) {
			link, _, err := cloudwiring.OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			httptransport.SetCloudLine(s.cfg.Dir, link)
			s.ext.cloudPublish = cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
		}},
		{name: "cloud enabled but unsigned real link", want: "landed_and_safe", merge: true, change: func(t *testing.T, s *Server, _ *intSessPane, _ string) {
			cloudDir := t.TempDir()
			if _, err := nextconfig.Open(cloudDir).Set(map[string]any{domaincloud.KeyEnabled: true}); err != nil {
				t.Fatal(err)
			}
			link, _, err := cloudwiring.OpenLink(cloudtransport.LinkOptions{Dir: cloudDir})
			if err != nil {
				t.Fatal(err)
			}
			httptransport.SetCloudLine(s.cfg.Dir, link)
			s.ext.cloudPublish = cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
		}},
		{name: "cloud update gated unavailable", want: "landed_and_safe", merge: true, change: func(t *testing.T, s *Server, _ *intSessPane, _ string) {
			httptransport.SetCloudUnavailable(s.cfg.Dir)
			s.ext.cloudPublish = cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
		}},
		{name: "cloud phone", want: "cloud_viewer_present", merge: true, change: func(t *testing.T, s *Server, p *intSessPane, _ string) {
			cloudSvc := cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			cloudSvc.SetPublishService(intSessAutoCloseCloud{watchedSession: p.s.ID})
			s.ext.cloudPublish = cloudSvc
			t.Cleanup(func() { cloudSvc.SetPublishService(nil) })
		}},
		{name: "cloud phone viewing another Session", want: "landed_and_safe", merge: true, change: func(t *testing.T, s *Server, _ *intSessPane, _ string) {
			cloudSvc := cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			cloudSvc.SetPublishService(intSessAutoCloseCloud{watchedSession: "other-pane"})
			s.ext.cloudPublish = cloudSvc
			t.Cleanup(func() { cloudSvc.SetPublishService(nil) })
		}},
		{name: "native attachment", want: "terminal_viewer_present", merge: true, change: func(_ *testing.T, s *Server, p *intSessPane, _ string) {
			intSessAutoCloseBind(s, intSessAutoClosePane{intSessPane: p, attached: true})
		}},
		{name: "native viewer unknown", want: "terminal_viewer_unknown", merge: true, change: func(_ *testing.T, s *Server, p *intSessPane, _ string) {
			intSessAutoCloseBind(s, intSessAutoClosePane{intSessPane: p, unknown: true})
		}},
		{name: "review pending", want: "work_review_pending", merge: true, change: func(_ *testing.T, s *Server, _ *intSessPane, _ string) {
			intSessSetWorkSweep(s, func(context.Context, pa.WorkLink, bool) bool { return false })
		}},
		{name: "opted out", merge: true, task: func(r *brokerstate.Record) {
			off := false
			r.AssistantOwner.AutoClose = &off
		}},
		{name: "awaiting dispatcher", merge: true, task: func(r *brokerstate.Record) {
			r.State = model.StateBriefed
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, Pending: "correction"}
			r.Result.ReportRound = 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := intSessAutoCloseFixture(t)
			if tc.branch != "" {
				intSessAutoCloseGit(t, repo, "branch", "-m", tc.branch)
			}
			if tc.merge {
				intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
			}
			if tc.change != nil {
				tc.change(t, s, p, w)
			}
			intSessAutoCloseInsertTask(t, s, p, repo, w, base, tc.task)
			var notices []botsvc.WorkCloseBlocked
			s.broker.Bots.AssistantBridge = &botsvc.AssistantBridgeFuncs{
				OnWorkCloseBlocked: func(_ context.Context, d botsvc.WorkCloseBlocked) error {
					notices = append(notices, d)
					return nil
				},
			}
			s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
			kind, calls := "session.auto_close_refused", 0
			if tc.want == "landed_and_safe" {
				kind, calls = "session.auto_closed", 1
			}
			if reason := intSessAutoCloseReason(t, s, kind, p.s.ID); reason != tc.want || p.closeCalls != calls {
				t.Fatalf("reason %q, close calls %d; want %q, %d", reason, p.closeCalls, tc.want, calls)
			}
			record, _, err := s.broker.Ledger.Record(t.Context(), intSessAutoCloseTaskID)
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
					s.broker.Ledger.Clock = func() time.Time { return time.Now().Add(time.Minute) }
					s.broker.RecoverEffects(t.Context())
					s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
					s.broker.RecoverEffects(t.Context())
					if botsvc.ActionableWorkCloseBlocker(tc.want) {
						if len(notices) != 1 || notices[0].Code != tc.want {
							t.Fatalf("Bot notices: %+v, want one notice of %q", notices, tc.want)
						}
					} else if len(notices) != 0 {
						t.Fatalf("a passive wait posted Bot notices: %+v", notices)
					}
				}
			}
			if _, err := os.Stat(filepath.Join(w, "work.txt")); err != nil {
				t.Fatal("the close changed the checkout:", err)
			}
		})
	}
}

func TestIntSessWorkAutoCloseRestartsWithDurableEvidenceAndRejectsReplacement(t *testing.T) {
	s, p, repo, w, base := intSessAutoCloseFixture(t)
	intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
	intSessAutoCloseInsertTask(t, s, p, repo, w, base, nil)
	s.intSessSweeps().SweepAutoClose(t.Context(), time.Now(), false)
	if p.closeCalls != 0 {
		t.Fatal("the event-driven pass bypassed the report grace")
	}
	p.closeErr = errors.New("injected failure after the guarded close started")
	s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
	if reason := intSessAutoCloseReason(t, s, "session.auto_close_started", p.s.ID); reason != "guarded" || p.closeCalls != 1 {
		t.Fatalf("interrupted attempt: %q, %d", reason, p.closeCalls)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := intSessNewAt(t, s.cfg.Dir)
	intSessAutoCloseBind(restarted, intSessAutoClosePane{intSessPane: p})
	p.closeErr = nil
	original := p.s.ConversationID
	p.s.ConversationID = "a different user conversation"
	p.s.Activity = session.Activity{At: time.Now().Add(-intSessWorkAutoCloseIdleLimit), Reason: session.ActivityRead}
	now := time.Now().Add(intSessWorkAutoCloseIdleLimit)
	restarted.intSessSweeps().SweepAutoClose(t.Context(), now, true)
	if p.closeCalls != 1 {
		t.Fatal("restart closed a replacement conversation")
	}
	p.s.ConversationID = original
	restarted.intSessConfigureInventory(*restarted.Inventory())
	restarted.intSessSweeps().SweepAutoClose(t.Context(), now, true)
	if reason := intSessAutoCloseReason(t, restarted, "session.auto_closed", p.s.ID); reason != "landed_and_safe" || p.closeCalls != 2 {
		t.Fatalf("resumed close: %q, %d (last refusal %q)", reason, p.closeCalls, intSessAutoCloseReason(t, restarted, "session.auto_close_refused", p.s.ID))
	}
	if _, err := os.Stat(filepath.Join(w, "work.txt")); err != nil {
		t.Fatal("work disappeared across restart:", err)
	}
}

func TestIntSessWorkAutoCloseRootNeedsCurrentReportAndLanding(t *testing.T) {
	s, p, repo, w, _ := intSessAutoCloseFixture(t)
	intSessAutoCloseGit(t, repo, "branch", "-m", "master")
	a := intSessBotRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000009")
	now := time.Now()
	if _, err := proposalstore.NewHandover(s.store.DB()).UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var r model.RootAssignment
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
	head := intSessAutoCloseGit(t, w, "rev-parse", "HEAD")
	s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
	if p.closeCalls != 0 {
		t.Fatal("Root without a report closed")
	}
	proof := contract.BrokerSessionDeliveryLanding{Commit: head, Checkout: w}
	if _, err := s.broker.ReportSessionDeliveryWithEvidence(t.Context(), p.s.ID, "Old report.", "", proof); err != nil {
		t.Fatal(err)
	}
	s.intSessSweeps().SweepAutoClose(t.Context(), now.Add(intSessWorkAutoCloseIdleLimit), false)
	if p.closeCalls != 0 {
		t.Fatal("legacy Root report authorized a close")
	}
	if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), p.s.ID, "Finished.", "", proof, session.ReportClose{Decision: "ready"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.store.LatestEvents(t.Context(), daemonports.SessionDeliveredEvent, []string{p.s.ID})
	if err != nil {
		t.Fatal(err)
	}
	var report daemonports.WorkRootCloseReport
	if err := json.Unmarshal(events[p.s.ID].Payload, &report); err != nil {
		t.Fatal(err)
	}
	if _, err := proposalstore.NewHandover(s.store.DB()).UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var assignment model.RootAssignment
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
	now = time.Now().Add(intSessWorkAutoCloseIdleLimit)
	s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
	if reason := intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID); reason != "work_commit_not_on_target" {
		t.Fatalf("unlanded Root refusal: %q", reason)
	}
	intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
	s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
	stored, err := s.broker.Coordination.RootAssignmentByID(t.Context(), a.ID)
	if err != nil || stored.Closure == nil || !stored.Closure.Safe || stored.Closure.Forced || p.closeCalls != 1 {
		t.Fatalf("Root receipt %+v, closes %d, err %v", stored.Closure, p.closeCalls, err)
	}
}

func TestIntSessWorkAutoCloseKeepsReportedReasonAcrossRestart(t *testing.T) {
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
			s, p, repo, w, base := intSessAutoCloseFixture(t)
			intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
			c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
				r.Result.Close = tc.close
				r.Result.Summary = "Delivered."
			})
			s.intSessSweeps().SweepAutoClose(t.Context(), c.ready.Add(intSessWorkAutoCloseIdleLimit-time.Second), false)
			if p.closeCalls != 0 {
				t.Fatal("closed within grace")
			}
			if err := s.store.Close(); err != nil {
				t.Fatal(err)
			}
			s = intSessNewAt(t, s.cfg.Dir)
			intSessAutoCloseBind(s, intSessAutoClosePane{intSessPane: p})
			record, _, err := s.broker.Ledger.Record(t.Context(), c.id)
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
				own, _ := ownOverlayOf(s, t.Context(), []ownrecords.Live{daemonports.SessionLive(p.s)}, []brokerstate.Record{record}, nil, nil)
				if len(own.Tasks) != 1 || own.Tasks[0].ReportClose == nil || *own.Tasks[0].ReportClose != want {
					t.Fatalf("Session list decision = %+v", own)
				}
			}
			s.intSessSweeps().SweepAutoClose(t.Context(), c.ready.Add(intSessWorkAutoCloseIdleLimit-time.Second), false)
			if p.closeCalls != 0 {
				t.Fatal("restart erased remaining grace")
			}
			s.intSessSweeps().SweepAutoClose(t.Context(), c.ready.Add(intSessWorkAutoCloseIdleLimit), false)
			if (p.closeCalls == 1) != tc.didClose {
				t.Fatalf("close calls after grace: %d", p.closeCalls)
			}
		})
	}
}

func TestIntSessWorkAutoCloseGitCost(t *testing.T) {
	s, p, repo, w, base := intSessAutoCloseFixture(t)
	intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
	c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, nil)
	p.closeErr = errors.New("keep fixture around for fallback measurement")
	p.s.Activity = session.Activity{At: c.ready.Add(-intSessWorkAutoCloseIdleLimit), Reason: session.ActivityRead}
	for _, tc := range []struct {
		name           string
		now            time.Time
		view, fallback bool
	}{
		{name: "within report grace", now: c.ready},
		{name: "actively viewed", now: c.ready.Add(intSessWorkAutoCloseIdleLimit), view: true},
		{name: "event-driven eligible", now: c.ready.Add(intSessWorkAutoCloseIdleLimit)},
		{name: "fallback eligible", now: c.ready.Add(intSessWorkAutoCloseIdleLimit + intSessWorkAutoCloseSweepLimit), fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "git.jsonl")
			t.Setenv("GIT_TRACE2_EVENT", trace)
			if tc.view {
				viewWorkSession(s, p.s.ID, time.Now().Add(intSessWorkAutoCloseIdleLimit))
				defer viewWorkSession(s, p.s.ID, time.Now().Add(-intSessWorkAutoCloseIdleLimit))
			}
			start := time.Now()
			s.intSessSweeps().SweepAutoClose(t.Context(), tc.now, tc.fallback)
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

func TestIntSessBotRootCloseUsesProjectGit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		externalCWD    bool
		externalProof  string
		projectWT      bool
		projectCWD     bool
		projectProof   bool
		separateGitDir bool
		dirty          bool
		wantCode       string
	}{
		{name: "no changes or landing proof"},
		{name: "other repository working directory without landing proof", externalCWD: true},
		{name: "other repository structured evidence", externalProof: "evidence"},
		{name: "other repository explicit landing", externalCWD: true, externalProof: "landing"},
		{name: "dirty Project checkout", externalCWD: true, externalProof: "evidence", dirty: true, wantCode: "work_checkout_dirty"},
		{name: "unmerged Project worktree", externalProof: "evidence", projectWT: true, wantCode: "work_commit_not_on_target"},
		{name: "unmerged assigned worktree while in another repository", externalCWD: true, projectWT: true, wantCode: "work_commit_not_on_target"},
		{name: "unmerged Project worktree named in the report", projectProof: true, wantCode: "work_commit_not_on_target"},
		{name: "unmerged live worktree with a separate Git directory", projectCWD: true, separateGitDir: true, wantCode: "work_commit_not_on_target"},
		{name: "unmerged reported worktree with a separate Git directory", projectProof: true, separateGitDir: true, wantCode: "work_commit_not_on_target"},
	} {
		for _, how := range []string{"manual", "automatic"} {
			t.Run(tc.name+"/"+how, func(t *testing.T) {
				var initArgs []string
				if tc.separateGitDir {
					initArgs = []string{"--separate-git-dir", filepath.Join(t.TempDir(), "git-admin")}
				}
				s, p, repo, w, _ := intSessAutoCloseFixture(t, initArgs...)
				projectCheckout := repo
				if tc.projectWT {
					projectCheckout = w
				}
				p.s.CWD = projectCheckout
				if tc.projectCWD {
					p.s.CWD = w
				}
				const summary = "Finished the assigned work."
				var proof contract.BrokerSessionDeliveryLanding
				var evidence string
				if tc.externalCWD || tc.externalProof != "" {
					other := t.TempDir()
					intSessAutoCloseGit(t, other, "init", "-b", "main")
					intSessAutoCloseGit(t, other, "commit", "--allow-empty", "-m", "External base")
					base := intSessAutoCloseGit(t, other, "rev-parse", "HEAD")
					if err := os.WriteFile(filepath.Join(other, "delivery.txt"), []byte("delivered elsewhere\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					intSessAutoCloseGit(t, other, "add", "delivery.txt")
					intSessAutoCloseGit(t, other, "commit", "-m", "External delivery")
					head := intSessAutoCloseGit(t, other, "rev-parse", "HEAD")
					if tc.externalCWD {
						p.s.CWD = other
					}
					switch tc.externalProof {
					case "landing":
						proof = contract.BrokerSessionDeliveryLanding{Checkout: other, Commit: head}
					case "evidence":
						raw, err := json.Marshal(map[string]any{
							"schema_version": 1, "summary": summary,
							"baseline_sha256": strings.Repeat("a", 64), "manifest_sha256": strings.Repeat("b", 64),
							"git_receipt": map[string]any{
								"schemaVersion": 1, "ok": true, "root": other, "baselineHead": base,
								"head": head, "commits": []string{head}, "ownedFiles": 1, "issues": []string{},
							},
						})
						if err != nil {
							t.Fatal(err)
						}
						evidence = string(raw)
					}
				}
				if tc.projectProof {
					proof = contract.BrokerSessionDeliveryLanding{Checkout: w, Commit: intSessAutoCloseGit(t, w, "rev-parse", "HEAD")}
				}
				a := intSessBotRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000011")
				handover := proposalstore.NewHandover(s.store.DB())
				if _, err := handover.UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
					a.ProjectDir = projectCheckout
					a.BriefedAt = ownrecords.ProcessStart(p.s.PID).Unix()
					o.Record, _ = json.Marshal(a)
					return &o, nil, nil
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), p.s.ID, summary, evidence, proof, session.ReportClose{Decision: "ready"}); err != nil {
					t.Fatal(err)
				}
				events, err := s.store.LatestEvents(t.Context(), daemonports.SessionDeliveredEvent, []string{p.s.ID})
				if err != nil {
					t.Fatal(err)
				}
				var report daemonports.WorkRootCloseReport
				if err := json.Unmarshal(events[p.s.ID].Payload, &report); err != nil {
					t.Fatal(err)
				}
				if _, err := handover.UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
					var assignment model.RootAssignment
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
				if tc.dirty {
					if err := os.WriteFile(filepath.Join(projectCheckout, "uncommitted.txt"), []byte("keep\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if how == "manual" {
					s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotRoot: s.sessionLifecycle.closeBotRoot}
					actor := intSessExplicitCloseActor(t, s, projectCheckout, a.BotOwner.Fence)
					_, err := s.broker.AssistantCloseWork(t.Context(), actor, a.ID, 0)
					if tc.wantCode == "" {
						if err != nil {
							t.Fatalf("manual close failed: %v", err)
						}
					} else {
						var refusal *pa.Failure
						if !errors.As(err, &refusal) || refusal.Code != pa.ReadOnly || refusal.Field != tc.wantCode {
							t.Fatalf("manual close = %+v, want pa_read_only with %s", err, tc.wantCode)
						}
					}
				} else {
					s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
					kind, want := "session.auto_closed", "landed_and_safe"
					if tc.wantCode != "" {
						kind, want = "session.auto_close_refused", tc.wantCode
					}
					if got := intSessAutoCloseReason(t, s, kind, p.s.ID); got != want {
						t.Fatalf("reason = %q, want %q (refusal = %q)", got, want, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
					}
				}
				stored, err := s.broker.Coordination.RootAssignmentByID(t.Context(), a.ID)
				if err != nil {
					t.Fatal(err)
				}
				if tc.wantCode != "" {
					if p.closeCalls != 0 || stored.Closure != nil {
						t.Fatalf("unsafe close calls = %d, receipt = %+v", p.closeCalls, stored.Closure)
					}
				} else if p.closeCalls != 1 || stored.Closure == nil || !stored.Closure.Safe || stored.Closure.Forced {
					t.Fatalf("close calls = %d, receipt = %+v, want one safe close", p.closeCalls, stored.Closure)
				}
			})
		}
	}
}

func TestIntSessWorkAutoCloseReadOnlyChildSettlesAndClosesWithoutCommits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*testing.T, string)
		wantClose int
		wantState model.State
	}{
		{name: "clean read-only child settles and auto-closes", wantClose: 1, wantState: model.StateSuccess},
		{name: "dirty read-only child stays open", mutate: func(t *testing.T, w string) {
			if err := os.WriteFile(filepath.Join(w, "notes.txt"), []byte("unsaved\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, wantClose: 0, wantState: model.StateBriefed},
		{name: "read-only child with unexpected commit stays open", mutate: func(t *testing.T, w string) {
			if err := os.WriteFile(filepath.Join(w, "oops.txt"), []byte("change\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			intSessAutoCloseGit(t, w, "add", "oops.txt")
			intSessAutoCloseGit(t, w, "commit", "-m", "Unexpected write")
		}, wantClose: 0, wantState: model.StateBriefed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, base := intSessAutoCloseFixture(t)
			// Reset the fixture worktree back to base so it represents a clean read-only task.
			intSessAutoCloseGit(t, w, "reset", "--hard", base)
			c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
				r.State, r.Landing = model.StateBriefed, nil
				r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
				r.Worktree.Head = base
				r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
				r.Result.ReportRound = 1
			})
			if tc.mutate != nil {
				tc.mutate(t, w)
			}
			now := time.Now().Add(intSessWorkAutoCloseIdleLimit)
			s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
			r, _, err := s.broker.Ledger.Record(t.Context(), c.id)
			if err != nil || r.State != tc.wantState {
				t.Fatalf("after review settle: state=%v (want %v), landing=%+v, err=%v", r.State, tc.wantState, r.Landing, err)
			}
			if tc.wantClose == 0 {
				if p.closeCalls != 0 {
					t.Fatalf("unsafe read-only child closed: %d", p.closeCalls)
				}
				return
			}
			if r.Landing == nil || r.Landing.State != model.LandingNothingToLand {
				t.Fatalf("expected nothing_to_land, got %+v", r.Landing)
			}
			if p.closeCalls != 1 {
				t.Fatalf("read-only child was not closed immediately after nothing_to_land: %d", p.closeCalls)
			}
			if got := intSessAutoCloseReason(t, s, "session.auto_closed", p.s.ID); got != "landed_and_safe" {
				t.Fatalf("close reason = %q, want landed_and_safe", got)
			}
		})
	}
}

func TestIntSessWorkAutoCloseReadOnlyChildWaitsForReviewThenClosesWithoutBlocker(t *testing.T) {
	s, p, repo, w, base := intSessAutoCloseFixture(t)
	intSessAutoCloseGit(t, w, "reset", "--hard", base)
	reviewDone := false
	intSessSetWorkSweep(s, func(context.Context, pa.WorkLink, bool) bool { return reviewDone })
	c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
		r.State, r.Landing = model.StateBriefed, nil
		r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
		r.Worktree.Head = base
		r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
		r.Result.Close = &session.ReportClose{Decision: "ready"}
	})
	rec, _, err := s.broker.Ledger.Record(t.Context(), c.id)
	if err != nil {
		t.Fatal(err)
	}
	if blocker := orchestrator.WorkAutoCloseChildBlocker(rec); blocker != "" {
		t.Fatalf("read-only ready auto_close child blocker = %q, want empty", blocker)
	}
	now := time.Now().Add(intSessWorkAutoCloseIdleLimit)
	// While the dispatcher's review turn is still in progress, wait quietly
	// without closing and without posting an automatic-close-blocked notice.
	s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
	if p.closeCalls != 0 {
		t.Fatalf("closed before review turn settled: %d", p.closeCalls)
	}
	if got := intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "" {
		t.Fatalf("unexpected refusal while review pending: %q", got)
	}
	// Once the review turn finishes, the next pass settles nothing_to_land and
	// closes the clean read-only Session immediately.
	reviewDone = true
	s.intSessSweeps().SweepAutoClose(t.Context(), now.Add(time.Second), false)
	rec, _, err = s.broker.Ledger.Record(t.Context(), c.id)
	if err != nil || rec.State != model.StateSuccess || rec.Landing == nil || rec.Landing.State != model.LandingNothingToLand {
		t.Fatalf("after review finished: state=%v landing=%+v err=%v", rec.State, rec.Landing, err)
	}
	if p.closeCalls != 1 {
		t.Fatalf("close calls after review finished = %d, want 1", p.closeCalls)
	}
}

func TestIntSessBotCloseChildAuditsAndClosesLandedOrNoChangeSession(t *testing.T) {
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
			s, p, repo, w, base := intSessAutoCloseFixture(t)
			s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotChild: func(ctx context.Context, r brokerstate.Record) error {
				return closeBotChild(s, ctx, r)
			}}
			if tc.resetBase {
				intSessAutoCloseGit(t, w, "reset", "--hard", base)
			}
			if tc.merge {
				intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
			}
			key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
			scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
			fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
			auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
				Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
					return botsvc.AssistantCurrent{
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
			s.broker.Bots.AssistantAuthority = auth
			actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
				r.State, r.Landing = model.StateBriefed, nil
				r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
				r.AssistantOwner = &model.AssistantOwner{Fence: fence}
				r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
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
				if got := intSessAutoCloseReason(t, s, "session.bot_closed", p.s.ID); got != "dispatcher_closed_safe" {
					t.Fatalf("close reason = %q, want dispatcher_closed_safe", got)
				}
			}
		})
	}
}

type intSessAutoCloseProbingCloud struct {
	mu         sync.Mutex
	watching   bool
	afterProbe bool
	probeCalls int
	probedID   string
}

func (c *intSessAutoCloseProbingCloud) TaskListChanged() {}
func (c *intSessAutoCloseProbingCloud) TaskListReading() capacity.Reading {
	return capacity.Reading{Known: true}
}

func (c *intSessAutoCloseProbingCloud) SessionViewer(_ string, _ time.Duration) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watching, true
}

func (c *intSessAutoCloseProbingCloud) ProbeSessionViewer(_ context.Context, id string, _ time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probeCalls++
	c.probedID = id
	c.watching = c.afterProbe
}

func TestIntSessWorkAutoCloseProbesStaleCloudViewerBeforeClosing(t *testing.T) {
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
			s, p, repo, w, base := intSessAutoCloseFixture(t)
			s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotChild: func(ctx context.Context, r brokerstate.Record) error {
				return closeBotChild(s, ctx, r)
			}}
			intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
			cloud := &intSessAutoCloseProbingCloud{watching: true, afterProbe: tc.afterProbe}
			cloudSvc := cloudhttp.New(cloudhttp.Options{StateDir: s.cfg.Dir})
			cloudSvc.SetPublishService(cloud)
			s.ext.cloudPublish = cloudSvc
			t.Cleanup(func() { cloudSvc.SetPublishService(nil) })
			if tc.viaBot {
				key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
				scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
				fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
				auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
					Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
						return botsvc.AssistantCurrent{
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
				s.broker.Bots.AssistantAuthority = auth
				actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
					r.State, r.Landing = model.StateBriefed, nil
					r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
					r.AssistantOwner = &model.AssistantOwner{Fence: fence}
					r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
					r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: &session.ReportClose{Decision: "ready"}}
				})
				link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 1)
				if err != nil || link.CloseScheduled != (tc.wantClose == 0) {
					t.Fatalf("AssistantCloseWork scheduled=%t, error=%v", link.CloseScheduled, err)
				}
			} else {
				intSessAutoCloseInsertTask(t, s, p, repo, w, base, nil)
				s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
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

func TestIntSessWorkAutoCloseClosesCleanedUpLandedAndReadOnlyChildren(t *testing.T) {
	t.Run("landed child closes after worktree and branch are removed", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
		intSessAutoCloseInsertTask(t, s, p, repo, w, base, nil)
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-d", intSessAutoCloseBranch)
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up landed child was not closed: %d (refusal=%q)", p.closeCalls, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
		if got := intSessAutoCloseReason(t, s, "session.auto_closed", p.s.ID); got != "landed_and_safe" {
			t.Fatalf("close reason = %q, want landed_and_safe", got)
		}
	})

	t.Run("nothing_to_land child closes after worktree and branch are removed", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		intSessAutoCloseGit(t, w, "reset", "--hard", base)
		intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.Worktree.Head = base
			r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, At: r.FinishedAt}
		})
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-d", intSessAutoCloseBranch)
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up nothing_to_land child was not closed: %d (refusal=%q)", p.closeCalls, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
	})

	t.Run("landed child whose commit is no longer on main stays open after branch removal", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
		intSessAutoCloseInsertTask(t, s, p, repo, w, base, nil)
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-d", intSessAutoCloseBranch)
		intSessAutoCloseGit(t, repo, "reset", "--hard", base)
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 0 {
			t.Fatalf("unmerged commit closed: %d", p.closeCalls)
		}
		if got := intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "work_commit_not_on_target" {
			t.Fatalf("refusal = %q, want work_commit_not_on_target", got)
		}
	})

	t.Run("awaiting_dispatcher child merged and cleaned up settles review, records landed, and closes", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result.ReportRound = 1
		})
		intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-d", intSessAutoCloseBranch)
		now := time.Now().Add(intSessWorkAutoCloseIdleLimit)
		s.intSessSweeps().SweepAutoClose(t.Context(), now, false)
		r, _, err := s.broker.Ledger.Record(t.Context(), c.id)
		if err != nil || r.State != model.StateSuccess || r.Landing == nil || r.Landing.State != model.LandingLanded {
			t.Fatalf("after review settle: state=%v landing=%+v err=%v", r.State, r.Landing, err)
		}
		if got := intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "" {
			t.Fatalf("unexpected refusal during landing grace: %q", got)
		}
		s.intSessSweeps().SweepAutoClose(t.Context(), r.Landing.At.Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 1 {
			t.Fatalf("cleaned-up settled child did not close after grace: %d (refusal=%q)", p.closeCalls, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
	})

	t.Run("awaiting_dispatcher child with deleted branch but unmerged commit stays open", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result.ReportRound = 1
		})
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-D", intSessAutoCloseBranch)
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		r, _, err := s.broker.Ledger.Record(t.Context(), c.id)
		if err != nil || r.State != model.StateBriefed {
			t.Fatalf("unmerged deleted-branch child changed state: state=%v err=%v", r.State, err)
		}
		if p.closeCalls != 0 {
			t.Fatalf("unmerged deleted-branch child closed: %d", p.closeCalls)
		}
		if got := intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID); got != "work_commit_not_on_target" {
			t.Fatalf("refusal = %q, want work_commit_not_on_target", got)
		}
	})

	t.Run("bot close after merging and removing worktree and branch records landed and closes", func(t *testing.T) {
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotChild: func(ctx context.Context, r brokerstate.Record) error {
			return closeBotChild(s, ctx, r)
		}}
		key := pa.BotKey{MachineID: "m", BotID: "fixture-bot"}
		scope := pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject}
		fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "bind", Generation: 1}
		auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
			Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
				return botsvc.AssistantCurrent{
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
		s.broker.Bots.AssistantAuthority = auth
		actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: &session.ReportClose{Decision: "ready"}}
		})
		intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
		intSessAutoCloseGit(t, repo, "worktree", "remove", w)
		intSessAutoCloseGit(t, repo, "branch", "-d", intSessAutoCloseBranch)
		if _, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 1); err != nil {
			t.Fatalf("AssistantCloseWork: %v", err)
		}
		r, _, err := s.broker.Ledger.Record(t.Context(), c.id)
		if err != nil || r.Landing == nil || r.Landing.State != model.LandingLanded {
			t.Fatalf("after bot close: landing=%+v err=%v", r.Landing, err)
		}
		if p.closeCalls != 1 {
			t.Fatalf("bot close calls = %d, want 1", p.closeCalls)
		}
	})
}

func TestIntSessAmendedLandedChildCanCloseAfterItsReply(t *testing.T) {
	s, p, repo, w, base := intSessAutoCloseFixture(t)
	intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
	fence := pa.Fence{
		Key: pa.BotKey{MachineID: "m", BotID: "fixture-bot"}, ConversationID: "chat", BindingID: "bind", Generation: 1,
		Project: pa.ProjectScope{MachineID: "m", ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject},
	}
	actor := intSessExplicitCloseActor(t, s, repo, fence)
	s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotChild: func(ctx context.Context, r brokerstate.Record) error {
		return closeBotChild(s, ctx, r)
	}}
	c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
		disabled := false
		r.AssistantOwner = &model.AssistantOwner{Fence: fence, AutoClose: &disabled}
		r.AssistantReview = &model.AssistantReview{Round: 1, EndReason: "timed_out", ReportedAt: r.FinishedAt}
		r.Result.ReportRound = 1
		r.Result.Close = &session.ReportClose{Decision: "keep", Reason: "Waiting for the dispatcher."}
	})
	p.s.State, p.screen = session.StateWorking, "✻ Working…"
	amend := func() {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/orchestrator/tasks/"+c.id+"/complete?mode=close_amendment",
			strings.NewReader(`{"close":{"decision":"ready"},"input_revision":0}`))
		req.Header.Set(beatsvc.HeaderTaskSecret, intSessAutoCloseTaskSecret)
		req.Header.Set("Idempotency-Key", "fixture-close")
		resp := httptest.NewRecorder()
		s.intSessBrokerRoute(resp, req)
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
	s.freshReading(t.Context())
	s.intSessSweeps().SweepAutoClose(t.Context(), time.Now(), false)
	record, _, err := s.broker.Ledger.Record(t.Context(), c.id)
	if err != nil || record.ChildCloseScheduled() || p.closeCalls != 1 {
		t.Fatalf("queued child close did not complete: pending %t, closes %d, err %v (last refusal %q)", record.ChildCloseScheduled(), p.closeCalls, err, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
	}
}

type intSessWorktreeUse struct {
	resourcesvc.ResourceFSPort
	path     string
	presence string
}

func (f *intSessWorktreeUse) UsePresence(ctx context.Context, path string) string {
	if path == f.path {
		return f.presence
	}
	return f.ResourceFSPort.UsePresence(ctx, path)
}

func TestIntSessBotCloseFailedChild(t *testing.T) {
	setup := func(t *testing.T, resetBase bool) (*Server, *intSessPane, string, string, string, pa.Fence, pa.AssistantExecutionActor) {
		t.Helper()
		s, p, repo, w, base := intSessAutoCloseFixture(t)
		// A runner may hide another process's descriptors. This fixture
		// controls the use evidence, while the adapter tests cover its read.
		resourceFS := s.broker.ResourceService().FS
		s.broker.ResourceService().FS = &intSessWorktreeUse{ResourceFSPort: resourceFS, path: w, presence: "absent"}
		s.broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnCloseBotChild: func(ctx context.Context, r brokerstate.Record) error {
			return closeBotChild(s, ctx, r)
		}}
		if resetBase {
			intSessAutoCloseGit(t, w, "reset", "--hard", base)
		}
		fence := pa.Fence{
			Key: pa.BotKey{MachineID: "m", BotID: "fixture-bot"}, ConversationID: "chat", BindingID: "bind", Generation: 1,
			Project: pa.ProjectScope{MachineID: "m", ProjectID: "proj", CanonicalID: "canon", Kind: pa.RepositoryProject},
		}
		actor := intSessExplicitCloseActor(t, s, repo, fence)
		return s, p, repo, w, base, fence, actor
	}

	assertBranchExists := func(t *testing.T, s *Server, repo string) {
		t.Helper()
		exists, known := s.broker.Ledger.Resources.Git.BranchExists(t.Context(), repo, intSessAutoCloseBranch)
		if !known || !exists {
			t.Fatalf("branch %s existence = (%v, %v), want preserved", intSessAutoCloseBranch, exists, known)
		}
	}

	t.Run("read-only child reporting failure with ready closes terminal and removes worktree", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, true)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Read-only check failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Worktree.Head = base
		})
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil {
			t.Fatalf("AssistantCloseWork: %v", err)
		}
		if link.State != pa.WorkFailed || link.Landing != string(model.LandingNothingToLand) || link.CloseBlocker != "" {
			t.Fatalf("link = %+v, want failed + nothing_to_land + empty close_blocker", link)
		}
		if p.closeCalls != 1 {
			t.Fatalf("close calls = %d, want 1", p.closeCalls)
		}
		if _, err := os.Stat(w); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists after close: err=%v", w, err)
		}
		assertBranchExists(t, s, repo)
	})

	t.Run("failed child with declared claims and clean empty branch closes as nothing_to_land", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, true)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Blocked before editing."}
			r.Worktree.Head = base
		})
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil {
			t.Fatalf("AssistantCloseWork: %v", err)
		}
		if link.Landing != string(model.LandingNothingToLand) || link.CloseBlocker != "" || p.closeCalls != 1 {
			t.Fatalf("link=%+v closes=%d, want nothing_to_land and 1 close", link, p.closeCalls)
		}
		if _, err := os.Stat(w); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists after close: err=%v", w, err)
		}
		assertBranchExists(t, s, repo)
	})

	t.Run("terminal failed child already marked nothing_to_land closes on retry", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, true)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateFailure
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, EndReason: botsvc.ReviewClosed}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Worktree.Head = base
			r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, At: r.FinishedAt, Note: "manual nothing_to_land"}
		})
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil {
			t.Fatalf("AssistantCloseWork: %v", err)
		}
		if link.CloseBlocker != "" || p.closeCalls != 1 {
			t.Fatalf("link=%+v closes=%d, want empty close_blocker and 1 close", link, p.closeCalls)
		}
		if _, err := os.Stat(w); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists after close: err=%v", w, err)
		}
		assertBranchExists(t, s, repo)
	})

	t.Run("failed child with unlanded commit refuses until recorded abandoned then closes and preserves branch", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, false)
		commit := intSessAutoCloseGit(t, w, "rev-parse", "HEAD")
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Tests failed after commit.", Close: &session.ReportClose{Decision: "ready"}}
		})
		_, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		var refusal *pa.Failure
		if !errors.As(err, &refusal) || refusal.Code != pa.ReadOnly || refusal.Field != "work_commit_not_on_target" {
			t.Fatalf("close with unlanded commit = %v, want work_commit_not_on_target", err)
		}
		if p.closeCalls != 0 {
			t.Fatalf("unlanded failed child closed prematurely: %d", p.closeCalls)
		}
		if _, err := os.Stat(w); err != nil {
			t.Fatalf("unlanded worktree removed prematurely: %v", err)
		}
		if _, err := s.broker.Maintenance.ApplyLanding(t.Context(), c.id, brokerstate.LandingRequest{
			State: string(model.LandingAbandoned), Note: "discard failed attempt", Machine: true,
		}); err != nil {
			t.Fatalf("ApplyLanding abandoned: %v", err)
		}
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil {
			t.Fatalf("AssistantCloseWork after abandoned: %v", err)
		}
		if link.Landing != string(model.LandingAbandoned) || link.CloseBlocker != "" || p.closeCalls != 1 {
			t.Fatalf("after abandoned: link=%+v closes=%d", link, p.closeCalls)
		}
		if _, err := os.Stat(w); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists after abandoned close: err=%v", w, err)
		}
		assertBranchExists(t, s, repo)
		if got := intSessAutoCloseGit(t, repo, "rev-parse", intSessAutoCloseBranch); got != commit {
			t.Fatalf("preserved branch commit = %s, want %s", got, commit)
		}
	})

	t.Run("abandoned failed child with dirty checkout refuses close", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, false)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateFailure
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, EndReason: botsvc.ReviewClosed}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Landing = &brokerstate.Landing{State: model.LandingAbandoned, DeliveryHead: r.Worktree.Head, At: r.FinishedAt, Note: "abandoned"}
		})
		if err := os.WriteFile(filepath.Join(w, "uncommitted.txt"), []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		var refusal *pa.Failure
		if !errors.As(err, &refusal) || refusal.Code != pa.ReadOnly || refusal.Field != "work_checkout_dirty" {
			t.Fatalf("dirty abandoned close = %v, want work_checkout_dirty", err)
		}
		if p.closeCalls != 0 {
			t.Fatalf("dirty abandoned child closed: %d", p.closeCalls)
		}
		if _, err := os.Stat(w); err != nil {
			t.Fatalf("dirty worktree removed: %v", err)
		}
	})

	t.Run("viewer-deferred close of failed child finishes and removes worktree after viewer leaves", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, true)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State, r.Landing = model.StateBriefed, nil
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Worktree.Head = base
		})
		viewWorkSession(s, p.s.ID, time.Now())
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil || !link.CloseScheduled || p.closeCalls != 0 {
			t.Fatalf("deferred close = %+v %v, closes=%d", link, err, p.closeCalls)
		}
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(3*time.Minute), false)
		if p.closeCalls != 1 {
			t.Fatalf("scheduled failed child close did not run after viewer left: closes=%d refusal=%q",
				p.closeCalls, intSessAutoCloseReason(t, s, "session.auto_close_refused", p.s.ID))
		}
		if _, err := os.Stat(w); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists after scheduled close: err=%v", w, err)
		}
		assertBranchExists(t, s, repo)
	})

	t.Run("background auto-close does not silently close unreviewed failed child", func(t *testing.T) {
		s, p, repo, w, base, fence, _ := setup(t, true)
		intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateFailure
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Worktree.Head = base
			r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, At: r.FinishedAt}
		})
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 0 {
			t.Fatalf("background auto-close closed unscheduled failed child: %d", p.closeCalls)
		}
		if _, err := os.Stat(w); err != nil {
			t.Fatalf("background auto-close removed worktree: %v", err)
		}
	})

	for _, evidence := range []struct {
		presence string
		reason   string
	}{
		{"present", resourcesvc.WhyOwnerPresent},
		{"unknown", resourcesvc.WhyOwnerUnknown},
	} {
		t.Run(evidence.presence+" worktree use keeps checkout and records kept receipt", func(t *testing.T) {
			s, p, repo, w, base, fence, actor := setup(t, true)
			tracked := filepath.Join(w, "open.txt")
			if err := os.WriteFile(tracked, []byte("tracked\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			intSessAutoCloseGit(t, w, "add", "open.txt")
			intSessAutoCloseGit(t, w, "commit", "-m", "Tracked file")
			intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
			head := intSessAutoCloseGit(t, w, "rev-parse", "HEAD")
			c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
				r.State, r.Landing = model.StateBriefed, nil
				r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"open.txt"}
				r.AssistantOwner = &model.AssistantOwner{Fence: fence}
				r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt}
				r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed after commit.", Close: &session.ReportClose{Decision: "ready"}}
				r.Worktree.Head = head
			})
			s.broker.ResourceService().FS.(*intSessWorktreeUse).presence = evidence.presence
			if _, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0); err != nil {
				t.Fatalf("AssistantCloseWork with worktree use evidence: %v", err)
			}
			if p.closeCalls != 1 {
				t.Fatalf("terminal close calls = %d, want 1", p.closeCalls)
			}
			if _, err := os.Stat(w); err != nil {
				t.Fatalf("worktree removed with unresolved use: %v", err)
			}
			row, err := s.broker.Ledger.Store.Handovers.ReclaimOf(t.Context(), c.id, resourcesvc.ReclaimWorktree)
			if err != nil || row.Outcome != resourcesvc.ReclaimKept || row.Reason != evidence.reason {
				t.Fatalf("reclaim receipt = %+v err=%v, want kept with %s", row, err, evidence.reason)
			}
		})
	}

	t.Run("successful child marked abandoned does not enter unscheduled background auto-close", func(t *testing.T) {
		s, p, repo, w, base, fence, _ := setup(t, false)
		intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateSuccess
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, EndReason: botsvc.ReviewClosed}
			r.Result = &taskdir.Result{Status: "success", ReportRound: 1, Summary: "Done.", Close: &session.ReportClose{Decision: "ready"}}
			r.Landing = &brokerstate.Landing{State: model.LandingAbandoned, DeliveryHead: r.Worktree.Head, At: r.FinishedAt, Note: "abandoned"}
		})
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(intSessWorkAutoCloseIdleLimit), false)
		if p.closeCalls != 0 {
			t.Fatalf("background auto-close closed successful abandoned child: %d", p.closeCalls)
		}
	})

	t.Run("legacy abandoned receipt without delivery head refuses until re-recorded and post-abandon commit refuses", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, false)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateFailure
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{"work.txt"}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, EndReason: botsvc.ReviewClosed}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Landing = &brokerstate.Landing{State: model.LandingAbandoned, At: r.FinishedAt, Note: "legacy abandoned"}
		})
		_, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		var refusal *pa.Failure
		if !errors.As(err, &refusal) || refusal.Field != "work_landing_unknown" {
			t.Fatalf("legacy abandoned without delivery head = %v, want work_landing_unknown", err)
		}
		if _, err := s.broker.Maintenance.ApplyLanding(t.Context(), c.id, brokerstate.LandingRequest{
			State: string(model.LandingAbandoned), Note: "legacy abandoned", Machine: true,
		}); err != nil {
			t.Fatalf("re-applying abandoned: %v", err)
		}
		if err := os.WriteFile(filepath.Join(w, "extra.txt"), []byte("after abandon\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		intSessAutoCloseGit(t, w, "add", "extra.txt")
		intSessAutoCloseGit(t, w, "commit", "-m", "Commit after abandon")
		_, err = s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if !errors.As(err, &refusal) || refusal.Field != "work_branch_moved" {
			t.Fatalf("post-abandon commit close = %v, want work_branch_moved", err)
		}
		if _, err := s.broker.Maintenance.ApplyLanding(t.Context(), c.id, brokerstate.LandingRequest{
			State: string(model.LandingAbandoned), Note: "discard extra commit too", Machine: true,
		}); err != nil {
			t.Fatalf("re-recording abandoned for new head: %v", err)
		}
		if _, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0); err != nil {
			t.Fatalf("AssistantCloseWork after re-recording abandoned: %v", err)
		}
		if p.closeCalls != 1 {
			t.Fatalf("close calls = %d, want 1", p.closeCalls)
		}
		row, err := s.broker.Ledger.Store.Handovers.ReclaimOf(t.Context(), c.id, resourcesvc.ReclaimWorktree)
		if err != nil || row.Outcome != resourcesvc.ReclaimRemoved {
			t.Fatalf("reclaim receipt = %+v err=%v, want removed", row, err)
		}
	})

	t.Run("auto-close disabled scheduled close and review-timed-out failed close clear close blocker", func(t *testing.T) {
		s, p, repo, w, base, fence, actor := setup(t, true)
		disabled := false
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateFailure
			r.Isolation, r.LeaseScope, r.Claims = "worktree", "worktree", []string{}
			r.AssistantOwner = &model.AssistantOwner{Fence: fence, AutoClose: &disabled}
			r.AssistantReview = &model.AssistantReview{Round: 1, ReportedAt: r.FinishedAt, EndReason: botsvc.ReviewTimeout}
			r.Result = &taskdir.Result{Status: "failure", ReportRound: 1, Summary: "Failed.", Close: &session.ReportClose{Decision: "ready"}}
			r.Worktree.Head = base
			r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, At: r.FinishedAt}
		})
		viewWorkSession(s, p.s.ID, time.Now())
		link, err := s.broker.AssistantCloseWork(t.Context(), actor, c.id, 0)
		if err != nil || !link.CloseScheduled || link.CloseBlocker != "" {
			t.Fatalf("scheduled close with auto_close=false and review timeout = %+v %v", link, err)
		}
		rec, _, err := s.broker.Ledger.Record(t.Context(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		if blocker := orchestrator.WorkAutoCloseChildBlocker(rec); blocker != "" {
			t.Fatalf("scheduled failed child blocker = %q, want empty", blocker)
		}
		s.intSessSweeps().SweepAutoClose(t.Context(), time.Now().Add(3*time.Minute), false)
		if p.closeCalls != 1 {
			t.Fatalf("scheduled close did not execute: %d", p.closeCalls)
		}
	})

	t.Run("bot worktree reclaim dry-run matches apply when primary branch switches away from main", func(t *testing.T) {
		s, p, repo, w, base, fence, _ := setup(t, false)
		intSessAutoCloseGit(t, repo, "merge", "--ff-only", intSessAutoCloseBranch)
		intSessAutoCloseGit(t, repo, "checkout", "-b", "other-line")
		past := time.Now().Add(-48 * time.Hour)
		c := intSessAutoCloseInsertTask(t, s, p, repo, w, base, func(r *brokerstate.Record) {
			r.State = model.StateSuccess
			r.FinishedAt = past
			r.ChildTerminalID = "%gone"
			r.AssistantOwner = &model.AssistantOwner{Fence: fence}
			r.Landing = &brokerstate.Landing{State: model.LandingLanded, Target: "main", Repo: repo, Commit: r.Worktree.Head, DeliveryHead: r.Worktree.Head, At: past}
		})
		s.broker.Host.Live = func(context.Context) []session.Session { return nil }
		s.broker.Beat.Reading = func(context.Context) session.Inventory {
			return session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true}, Sessions: []session.Session{{ID: "%other", Backend: session.BackendTmux}}}
		}
		dry, err := s.broker.Maintenance.Reclaim(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dry.Decisions {
			if d.Task == c.id && d.Subject == resourcesvc.ReclaimWorktree && d.Outcome != resourcesvc.ReclaimKept {
				t.Fatalf("dry-run decision = %+v, want kept to match apply proof", d)
			}
		}
	})
}
