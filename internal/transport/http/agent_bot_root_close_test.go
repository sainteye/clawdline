package http

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// botRootFor stores a Bot-opened Root Assignment whose executor is the
// pane's current process, as the broker records one it briefed.
func botRootFor(t *testing.T, s *Server, p *pane, terminal, id string) orchestrator.RootAssignment {
	t.Helper()
	start := ownrecords.ProcessStart(p.s.PID)
	if start.IsZero() {
		t.Fatal("the test process has no readable start time")
	}
	a := orchestrator.RootAssignment{ID: id, RequestID: "request-" + id, Assistant: string(p.s.Assistant), Label: "Integrate",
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
	record["executor"] = map[string]any{"terminal_id": terminal, "backend": string(p.s.Backend), "opened_at": start.Unix() - 5}
	raw, _ = json.Marshal(record)
	now := time.Now()
	if err := s.broker.Store.CreateOpened(t.Context(), store.TableRootAssignments,
		store.Opened{ID: id, State: a.State, Record: raw, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.broker.RootAssignmentByID(t.Context(), id)
	if err != nil || got.Executor == nil {
		t.Fatalf("stored Root = %+v %v", got, err)
	}
	return got
}

func botRootRefusal(err error) string {
	var r *orchestrator.BotRootCloseRefusal
	if errors.As(err, &r) {
		return r.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// A Bot closes the Session of a Root it opened through the ordinary agent
// close: never while it works, never a terminal that now runs another Root,
// and the close leaves the Root Assignment's closure receipt.
func TestABotClosesItsRootOnlyWhenTheAuditSaysSafe(t *testing.T) {
	s, target, repo, _, _ := autoCloseFixture(t)
	target.s.CWD = repo
	a := botRootFor(t, s, target, target.s.ID, "40000000-0000-4000-8000-000000000001")
	other := botRootFor(t, s, target, "pane-9", "40000000-0000-4000-8000-000000000002")

	if code := botRootRefusal(s.closeBotRoot(t.Context(), other)); code != "session_not_found" && code != "close_inventory_unavailable" {
		t.Fatalf("a Root whose Session is gone = %q", code)
	}
	wrong := a
	wrong.ID = other.ID
	if code := botRootRefusal(s.closeBotRoot(t.Context(), wrong)); code != "session_not_found" {
		t.Fatalf("another Root's id on this pane = %q, want session_not_found", code)
	}
	target.s.State, target.screen = session.StateWorking, "✻ Working…"
	if code := botRootRefusal(s.closeBotRoot(t.Context(), a)); code != "close_blocked" {
		t.Fatalf("a working Root = %q, want close_blocked", code)
	}
	if target.closeCalls != 0 {
		t.Fatal("a refused Bot close closed the Session")
	}
	target.s.State, target.screen = session.StateIdle, ""
	a = reportBotRootReady(t, s, target, repo, a)
	if err := s.closeBotRoot(t.Context(), a); err != nil {
		t.Fatalf("safe Bot close = %v", err)
	}
	if target.closeCalls != 1 {
		t.Fatalf("close calls = %d, want 1", target.closeCalls)
	}
	stored, err := s.broker.RootAssignmentByID(t.Context(), a.ID)
	if err != nil || stored.Closure == nil || stored.Closure.Forced || stored.Closure.TerminalID != target.s.ID {
		t.Fatalf("closure receipt = %+v %v", stored.Closure, err)
	}
}

func TestBotCloseOfCompletedRootWaitsForFinalReply(t *testing.T) {
	for _, tc := range []struct {
		name, blocked string
		before, after func(*testing.T, *Server, *pane, string, string)
	}{
		{name: "closes once idle"},
		{name: "dirty", blocked: "work_checkout_dirty", before: func(t *testing.T, _ *Server, _ *pane, repo, _ string) {
			if err := os.WriteFile(filepath.Join(repo, "draft.txt"), []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unmerged", blocked: "work_commit_not_on_target", before: func(_ *testing.T, _ *Server, p *pane, _, w string) {
			p.s.CWD = w
		}},
		{name: "Bot input invalidates the finished report", after: func(t *testing.T, s *Server, p *pane, repo, _ string) {
			const id = "40000000-0000-4000-8000-000000000014"
			a, err := s.broker.RootAssignmentByID(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			actor := explicitCloseActor(t, s, repo, a.BotOwner.Fence)
			s.broker.Sessions = orchestrator.SessionObserverPortFuncs{
				OnMatchRootWorkProcess: func(root orchestrator.RootAssignment, row session.Session) bool {
					return root.ID == id && row.ConversationID == p.s.ConversationID && row.PID == p.s.PID
				},
			}
			wrote := false
			s.broker.TerminalIO = &orchestrator.TerminalPortFuncs{
				OnType: func(context.Context, string, string) error {
					t.Fatal("unbound write")
					return nil
				},
				OnTypeBoundWork: func(ctx context.Context, row session.Session, _ string, before func(context.Context, session.Session) error) error {
					if err := before(ctx, row); err != nil {
						return err
					}
					current, err := s.broker.RootAssignmentByID(ctx, id)
					if err != nil || current.BotOwner.WorkInputRevision != 1 {
						t.Fatalf("input was not durable before typing: %+v %v", current.BotOwner, err)
					}
					wrote = true
					return nil
				},
			}
			p.s.State, p.screen = session.StateIdle, ""
			if relayed, err := s.broker.AssistantMessageWork(t.Context(), actor, id, "Please continue this task.", "continue-work"); err != nil ||
				relayed.Stage != orchestrator.StageDelivered || !wrote {
				t.Fatalf("follow-up message = %+v %v, typed %t", relayed, err, wrote)
			}
		}},

		{name: "following run invalidates request", after: func(t *testing.T, s *Server, p *pane, _, _ string) {
			if err := s.store.Append(t.Context(), store.Event{Kind: app.EventRunLatest, Subject: p.s.ConversationID, Payload: []byte(`{}`)}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repo, w, _ := autoCloseFixture(t)
			a := botRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000014")
			p.s.CWD = repo
			a = reportBotRootReady(t, s, p, repo, a)
			actor := explicitCloseActor(t, s, repo, a.BotOwner.Fence)
			s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnCloseBotRoot: s.closeBotRoot}
			p.s.State, p.screen = session.StateWorking, "✻ Working…"
			if tc.before != nil {
				tc.before(t, s, p, repo, w)
			}
			for range 2 {
				link, err := s.broker.AssistantCloseWork(t.Context(), actor, a.ID, 0)
				if tc.blocked != "" {
					var failure *pa.Failure
					if !errors.As(err, &failure) || failure.Code != pa.ReadOnly || failure.Field != tc.blocked || link.CloseScheduled {
						t.Fatalf("refused close = %+v %v, want %s", link, err, tc.blocked)
					}
				} else if err != nil || !link.CloseScheduled || link.State != pa.WorkCompleted {
					t.Fatalf("close during final reply = %+v %v, want scheduled", link, err)
				}
			}
			if p.closeCalls != 0 {
				t.Fatal("closed the Root during the final reply")
			}
			if tc.after != nil {
				tc.after(t, s, p, repo, w)
			}
			p.s.State, p.screen = session.StateIdle, ""
			s.workAutoClosePass(t.Context(), time.Now(), false)
			got, err := s.broker.RootAssignmentByID(t.Context(), a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.before != nil || tc.after != nil {
				if got.Closure != nil || p.closeCalls != 0 || orchestrator.AssistantRootLink(got).CloseScheduled {
					t.Fatalf("the blocked Root should stay open: %+v, %d closes", got.Closure, p.closeCalls)
				}
			} else if got.Closure == nil || got.Closure.Forced || got.Closure.Method != "scheduled" || p.closeCalls != 1 {
				t.Fatalf("queued close did not complete: %+v, %d closes", got.Closure, p.closeCalls)
			}
		})
	}
}

func explicitCloseActor(t *testing.T, s *Server, repo string, fence pa.Fence) pa.AssistantExecutionActor {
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
	s.broker.AssistantAuthority = auth
	actor, err := auth.Issue(t.Context(), fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func reportBotRootReady(t *testing.T, s *Server, p *pane, repo string, a orchestrator.RootAssignment) orchestrator.RootAssignment {
	t.Helper()
	if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
		a.ProjectDir, a.BriefedAt = repo, ownrecords.ProcessStart(p.s.PID).Unix()
		o.Record, _ = json.Marshal(a)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.broker.ReportSessionDeliveryWithClose(t.Context(), p.s.ID, "Read-only work finished.", "",
		orchestrator.SessionDeliveryLanding{}, session.ReportClose{Decision: "ready"}); err != nil {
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
