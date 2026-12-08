package sessionlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// botRootFor stores a Bot-opened Root Assignment whose executor is the
// pane's current process, as the broker records one it briefed.
func botRootFor(t *testing.T, s *closeFixture, terminal, id string) orchestrator.RootAssignment {
	t.Helper()
	start := ownrecords.ProcessStart(s.row.PID)
	if start.IsZero() {
		t.Fatal("the test process has no readable start time")
	}
	a := orchestrator.RootAssignment{ID: id, RequestID: "request-" + id, Assistant: string(s.row.Assistant), Label: "Integrate",
		State: orchestrator.AssignmentBriefed, Ownership: "independent_root", CreatedAt: start.Unix() - 5,
		BriefedAt: start.Unix() + 1,
		BotOwner: &orchestrator.RootBotOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "machine", BotID: "atlas"},
			ConversationID: "bot-chat", BindingID: "binding", Generation: 1,
			Project: pa.ProjectScope{MachineID: "machine", ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}}, BotName: "Dispatcher"}}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	// The executor carries unexported launch fields, so it is written as
	// the stored JSON shape.
	var record map[string]any
	_ = json.Unmarshal(raw, &record)
	record["executor"] = map[string]any{"terminal_id": terminal, "backend": string(s.row.Backend), "opened_at": start.Unix() - 5}
	raw, _ = json.Marshal(record)
	now := time.Now()
	if err := proposalstore.NewHandover(s.broker.Store.(*store.BrokerStore).Store.DB()).CreateOpened(t.Context(), ledger.TableRootAssignments,
		ledger.Opened{ID: id, State: a.State, Record: raw, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.broker.RootAssignmentByID(t.Context(), id)
	if err != nil || got.Executor == nil {
		t.Fatalf("stored Root = %+v %v", got, err)
	}
	return got
}

func explicitCloseActor(t *testing.T, s *closeFixture, repo string, fence pa.Fence) pa.AssistantExecutionActor {
	t.Helper()
	auth, err := orchestrator.NewAssistantAuthority(orchestrator.AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (orchestrator.AssistantCurrent, error) {
			return orchestrator.AssistantCurrent{
				Fence: fence, Source: pa.SourceStatus{MachineID: fence.Key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
				Feature: pa.FeatureState{Enabled: true}, Project: pa.ProjectResolution{Scope: fence.Project, Directory: repo, Current: true, Available: true},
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
	return actor
}

func reportBotRootReady(t *testing.T, s *closeFixture, repo string, a orchestrator.RootAssignment) orchestrator.RootAssignment {
	t.Helper()
	if _, err := proposalstore.NewHandover(s.store.DB()).UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		a.ProjectDir, a.BriefedAt = repo, ownrecords.ProcessStart(s.row.PID).Unix()
		o.Record, _ = json.Marshal(a)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), s.row.ID, "Read-only work finished.", "",
		orchestrator.SessionDeliveryLanding{}, session.ReportClose{Decision: "ready"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.store.LatestEvents(t.Context(), daemonports.EventSessionDelivered, []string{s.row.ID})
	if err != nil {
		t.Fatal(err)
	}
	var report daemonports.WorkRootCloseReport
	if err := json.Unmarshal(events[s.row.ID].Payload, &report); err != nil {
		t.Fatal(err)
	}
	if _, err := proposalstore.NewHandover(s.store.DB()).UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var current orchestrator.RootAssignment
		if err := json.Unmarshal(o.Record, &current); err != nil {
			return nil, nil, err
		}
		current.BotOwner.DeliveredAt, current.BotOwner.DeliveryID, current.BotOwner.DeliveryClose = report.At, report.ID, report.Close
		disabled := false
		current.BotOwner.AutoClose = &disabled
		o.Record, _ = json.Marshal(current)
		a = current
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	return a
}

func closeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test",
		"-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newBotCloseFixture(t *testing.T) (*closeFixture, *workv2.Service, orchestrator.RootAssignment) {
	t.Helper()
	f := newCloseFixture(t)
	f.row.PID = os.Getpid()
	if ownrecords.ProcessStart(f.row.PID).IsZero() {
		t.Skip("no observable process start on this platform")
	}
	f.row.CWD = t.TempDir()
	closeGit(t, f.row.CWD, "init", "-b", "main")
	closeGit(t, f.row.CWD, "commit", "--allow-empty", "-m", "Base")
	f.broker.Resources.Git = git.New()
	f.broker.Processes = orchestrator.ProcessPortFuncs{OnStart: ownrecords.ProcessStart}
	f.runtime.CloseActions = func(string) daemonports.SessionLifecycleCloseActions {
		return app.Actions{
			Reading:   app.NewInventoryReading(f.runtime.FreshReading, 0),
			Terminals: []ports.TerminalHost{closeTerminal{fixture: f}},
			Owed:      func(context.Context) ([]task.Obligation, error) { return nil, nil },
		}
	}
	a := botRootFor(t, f, f.row.ID, "40000000-0000-4000-8000-000000000001")
	f.evidence.RootAssignment = a.ID
	f.broker.Sessions = orchestrator.SessionObserverPortFuncs{
		OnMatchRootWorkProcess: func(root orchestrator.RootAssignment, row session.Session) bool {
			return root.ID == a.ID && row.ConversationID == f.row.ConversationID && row.PID == f.row.PID
		},
	}
	f.runtime.RecordAuditedRootClosure = func(ctx context.Context, audit daemonports.WorkCloseAudit, row session.Session, method string) error {
		f.closeMethod = method
		return f.broker.RecordRootClosure(ctx, audit.RootAssignment, row, method, false)
	}
	work := workv2.New(f.broker.Dir)
	work.BindRuntime(daemonports.WorkRuntime{
		Store: f.store, Broker: f.broker, Reading: f.runtime.Reading,
		Close: daemonports.WorkCloseRuntime{
			AuditClose: f.AuditClose,
			CloseAudited: func(ctx context.Context, actor string, row session.Session) (session.Session, error) {
				return f.runtime.CloseActions(actor).CloseAudited(ctx, row)
			},
			RecordAuditedRootClosure: f.runtime.RecordAuditedRootClosure, RecordCloseEvent: f.RecordCloseEvent,
			ExternalViewerRefusal:      func(context.Context, session.Session, time.Duration) string { return "" },
			RefreshWorkAutoCloseViewer: func(context.Context, session.Session, time.Duration) {},
			Git:                        func() daemonports.WorkCloseGit { return f.broker.Resources.Git },
		},
	})
	f.runtime.RootCloseReport = work.RootCloseReport
	return f, work, a
}

func botRootRefusal(err error) (code, field string) {
	var refusal *orchestrator.BotRootCloseRefusal
	if errors.As(err, &refusal) {
		return refusal.Code, refusal.Field
	}
	if err != nil {
		return err.Error(), ""
	}
	return "", ""
}

func TestABotClosesItsRootOnlyWhenTheAuditSaysSafe(t *testing.T) {
	f, _, a := newBotCloseFixture(t)
	other := botRootFor(t, f, "pane-9", "40000000-0000-4000-8000-000000000002")
	if code, _ := botRootRefusal(f.CloseBotRoot(t.Context(), other)); code != "session_not_found" {
		t.Fatalf("absent Session: %q", code)
	}
	wrong := a
	wrong.ID = other.ID
	if code, _ := botRootRefusal(f.CloseBotRoot(t.Context(), wrong)); code != "session_not_found" {
		t.Fatalf("another Root's id on this pane: %q", code)
	}
	f.evidence.Closeability.State = contract.CloseabilityStateBlocked
	f.evidence.Closeability.Reasons = []contract.CloseReason{working(f.row.ID)}
	if code, field := botRootRefusal(f.CloseBotRoot(t.Context(), a)); code != "close_blocked" || field != "work_report_missing_or_superseded" {
		t.Fatalf("unreported Root: %q %q", code, field)
	}
	if len(f.closed) != 0 {
		t.Fatal("a refused Bot close closed the Session")
	}
	f.evidence.Closeability.State = contract.CloseabilityStateSafe
	f.evidence.Closeability.Reasons = nil
	a = reportBotRootReady(t, f, f.row.CWD, a)
	if err := f.CloseBotRoot(t.Context(), a); err != nil {
		code, field := botRootRefusal(err)
		t.Fatalf("safe Bot close: %v (%s %s)", err, code, field)
	}
	stored, err := f.broker.RootAssignmentByID(t.Context(), a.ID)
	if err != nil || stored.Closure == nil || stored.Closure.Forced || stored.Closure.TerminalID != f.row.ID ||
		len(f.closed) != 1 || f.closeMethod != "close" {
		t.Fatalf("closure receipt: %+v %v, closed %+v", stored.Closure, err, f.closed)
	}
}

func TestBotCloseOfCompletedRootWaitsForFinalReply(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		change      func(*testing.T, *closeFixture, orchestrator.RootAssignment)
	}{
		{name: "closes once idle"},
		{name: "dirty", field: "work_checkout_dirty", change: func(t *testing.T, f *closeFixture, _ orchestrator.RootAssignment) {
			if err := os.WriteFile(filepath.Join(f.row.CWD, "draft.txt"), []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unmerged", field: "work_commit_not_on_target", change: func(t *testing.T, f *closeFixture, _ orchestrator.RootAssignment) {
			base := closeGit(t, f.row.CWD, "rev-parse", "HEAD")
			pending := closeGit(t, f.row.CWD, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "Pending")
			rootReport := f.runtime.RootCloseReport
			f.runtime.RootCloseReport = func(ctx context.Context, a orchestrator.RootAssignment, row session.Session, run int64, legacy bool) (daemonports.WorkRootCloseReport, time.Time, string) {
				report, at, code := rootReport(ctx, a, row, run, legacy)
				report.Commit, report.Checkout = pending, f.row.CWD
				return report, at, code
			}
		}},
		{name: "following run invalidates request", change: func(t *testing.T, f *closeFixture, _ orchestrator.RootAssignment) {
			if err := f.store.Append(t.Context(), ledger.Event{Kind: app.EventRunLatest, Subject: f.row.ConversationID, Payload: []byte(`{}`)}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "Bot input invalidates the finished report", change: continueBotCloseRoot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, work, a := newBotCloseFixture(t)
			a = reportBotRootReady(t, f, f.row.CWD, a)
			f.row.State = session.StateWorking
			f.evidence.Closeability.State = contract.CloseabilityStateBlocked
			f.evidence.Closeability.Reasons = []contract.CloseReason{working(f.row.ID)}
			if tc.field != "" {
				tc.change(t, f, a)
				if code, field := botRootRefusal(f.CloseBotRoot(t.Context(), a)); code != "close_blocked" || field != tc.field {
					t.Fatalf("close refusal: %q %q", code, field)
				}
				return
			}
			for range 2 {
				if code, field := botRootRefusal(f.CloseBotRoot(t.Context(), a)); code != "close_scheduled" || field != "" {
					t.Fatalf("scheduled close: %q %q", code, field)
				}
			}
			if len(f.closed) != 0 {
				t.Fatal("closed during the final reply")
			}
			f.row.State = session.StateIdle
			f.evidence.Closeability.State = contract.CloseabilityStateSafe
			f.evidence.Closeability.Reasons = nil
			if tc.change != nil {
				tc.change(t, f, a)
			}
			work.SweepAutoClose(t.Context(), time.Now(), false)
			stored, err := f.broker.RootAssignmentByID(t.Context(), a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				if stored.Closure != nil || len(f.closed) != 0 || orchestrator.AssistantRootLink(stored).CloseScheduled {
					t.Fatalf("superseded Root closed or still scheduled: %+v", stored)
				}
			} else if stored.Closure == nil || stored.Closure.Forced || stored.Closure.Method != "scheduled" || len(f.closed) != 1 {
				t.Fatalf("queued close did not finish: %+v, closed %+v", stored.Closure, f.closed)
			}
		})
	}
}

func continueBotCloseRoot(t *testing.T, f *closeFixture, a orchestrator.RootAssignment) {
	t.Helper()
	actor := explicitCloseActor(t, f, f.row.CWD, a.BotOwner.Fence)
	wrote := false
	f.broker.TerminalIO = &orchestrator.TerminalPortFuncs{
		OnType: func(context.Context, string, string) error {
			t.Fatal("Bot input used an unbound write")
			return nil
		},
		OnTypeBoundWork: func(ctx context.Context, row session.Session, _ string, before func(context.Context, session.Session) error) error {
			if err := before(ctx, row); err != nil {
				return err
			}
			current, err := f.broker.RootAssignmentByID(ctx, a.ID)
			if err != nil || current.BotOwner.WorkInputRevision != 1 {
				t.Fatalf("input was not durable before typing: %+v %v", current.BotOwner, err)
			}
			wrote = true
			return nil
		},
	}
	if relayed, err := f.broker.AssistantMessageWork(t.Context(), actor, a.ID, "Please continue this task.", "continue-work"); err != nil ||
		relayed.Stage != orchestrator.StageDelivered || !wrote {
		t.Fatalf("follow-up message: %+v %v, typed %t", relayed, err, wrote)
	}
}

type closeTerminal struct {
	ports.TerminalHost
	fixture *closeFixture
}

func (closeTerminal) Name() string { return string(session.BackendTmux) }
func (h closeTerminal) Close(_ context.Context, row session.Session) error {
	h.fixture.closed = append(h.fixture.closed, row)
	return nil
}
