package http

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestRootReminderSweepProvesLandingInItsOwnWorktree(t *testing.T) {
	for _, target := range []string{"origin/main", "running dev"} {
		t.Run(target, func(t *testing.T) {
			s, p, repo, _, base := autoCloseFixture(t)
			a, collect := rootReminderFixture(t, s, p, repo)
			ctx := t.Context()
			dir := filepath.Join(s.cfg.Dir, "root-worktrees", "opener")
			if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			autoCloseGit(t, repo, "worktree", "add", "--detach", dir, base)
			dir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			owner, _ := json.Marshal(map[string]any{
				"kind": "root_checkout", "repository": repo, "path": dir, "base": base,
				"created_at": a.BriefedAt, "session": p.s.ConversationID, "terminal": p.s.ID,
			})
			if err := os.WriteFile(dir+".owner.json", owner, 0o600); err != nil {
				t.Fatal(err)
			}
			// Moving to the target is not attribution, even when the tip
			// really is on origin/main.
			autoCloseGit(t, repo, "commit", "--allow-empty", "-m", "Different Root's commit")
			other := autoCloseGit(t, repo, "rev-parse", "HEAD")
			autoCloseGit(t, repo, "update-ref", "refs/remotes/origin/main", other)
			autoCloseGit(t, dir, "reset", "--hard", other)
			now := time.Unix(a.BriefedAt, 0).Add(workAutoCloseIdleLimit)
			p.s.State = session.StateWorking
			p.s.Activity = session.Activity{At: now}
			rows := []session.Session{p.s}
			s.rootReminderPass(ctx, rows, now)
			s.broker.RecoverEffects(ctx)
			if len(*collect) > 0 {
				t.Fatalf("a reset attributed someone else's commit: %+v", *collect)
			}
			autoCloseGit(t, dir, "commit", "--allow-empty", "-m", "Root's own delivery")
			commit := autoCloseGit(t, dir, "rev-parse", "HEAD")
			if target == "origin/main" {
				autoCloseGit(t, repo, "update-ref", "refs/remotes/origin/main", commit)
			} else {
				s.version = "v3.2.0-dev." + commit[:7]
			}
			s.rootReminderPass(ctx, rows, now)
			s.rootReminderPass(ctx, rows, now)
			s.broker.RecoverEffects(ctx)
			if len(*collect) != 1 || (*collect)[0].Conditions != orchestrator.RootUnreportedLanded ||
				(*collect)[0].Commit != commit || (*collect)[0].DevVersion != s.version {
				t.Fatalf("landing notices: %+v", *collect)
			}
		})
	}
}

func TestRootReminderSweepDetectsKnownIdleAndStuckOnce(t *testing.T) {
	s, p, repo, _, _ := autoCloseFixture(t)
	a, collect := rootReminderFixture(t, s, p, repo)
	ctx := t.Context()
	p.s.Activity = session.Activity{At: time.Unix(a.BriefedAt, 0)}
	p.s.State = session.StateIdle
	now := p.s.Activity.At.Add(workAutoCloseIdleLimit)
	s.rootReminderPass(ctx, []session.Session{p.s}, p.s.Activity.At)
	s.rootReminderPass(ctx, []session.Session{p.s}, now.Add(-time.Second))
	s.broker.RecoverEffects(ctx)
	if len(*collect) != 0 {
		t.Fatal("reported during grace")
	}
	for range 2 {
		s.rootReminderPass(ctx, []session.Session{p.s}, now)
	}
	p.s.State = session.StateWorking
	s.rootReminderPass(ctx, []session.Session{p.s}, p.s.Activity.At.Add(rootUnreportedStuckLimit))
	s.rootReminderPass(ctx, []session.Session{p.s}, p.s.Activity.At.Add(rootUnreportedStuckLimit))
	s.broker.RecoverEffects(ctx)
	if len(*collect) != 2 {
		t.Fatalf("want one notice of each condition: %+v", *collect)
	}
	want := orchestrator.RootUnreportedIdle | orchestrator.RootUnreportedStuck
	for _, d := range *collect {
		want &^= d.Conditions
		if !strings.HasSuffix(d.Tail, "last output") || len(d.Tail) > rootUnreportedTailLimit {
			t.Fatalf("unbounded or incorrect output tail: %q", d.Tail)
		}
	}
	stored, err := s.broker.RootAssignmentByID(ctx, a.ID)
	if want != 0 || err != nil || orchestrator.AssistantRootLink(stored).State != "executing" {
		t.Fatalf("conditions or work state: %v, %+v, %v", want, stored, err)
	}
}

func rootReminderFixture(t *testing.T, s *Server, p *pane, repo string) (orchestrator.RootAssignment, *[]orchestrator.RootReminder) {
	t.Helper()
	a := botRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000009")
	a.ProjectDir = repo
	a.BotOwner.Command.Key = a.BotOwner.Fence.Key
	p.s.Observation.Freshness = session.FreshnessCurrent
	// Match the real inventory, which has a PID but no expected start.
	a.BriefedAt = ownrecords.ProcessStart(p.s.PID).Unix()
	if _, err := s.store.UpdateOpened(t.Context(), store.TableRootAssignments, a.ID, func(o store.Opened) (*store.Opened, []store.Event, error) {
		o.Record, _ = json.Marshal(a)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	s.ensureExt().sessionFeatures.SessionTail = func(session.Session) (transcript.Page, error) {
		return transcript.Page{Entries: []transcript.Entry{{Kind: transcript.KindAssistant, Text: strings.Repeat("輸", rootUnreportedTailLimit) + " last output"}}}, nil
	}
	var got []orchestrator.RootReminder
	s.broker.Clock = func() time.Time { return time.Now().Add(workAutoCloseIdleLimit) }
	s.broker.AssistantBridge = &orchestrator.AssistantBridgeFuncs{
		OnRootReminded: func(_ context.Context, d orchestrator.RootReminder, owner orchestrator.RootBotOwner) error {
			if owner.Fence != a.BotOwner.Fence {
				t.Errorf("reminder used another owner: %+v", owner)
			}
			got = append(got, d)
			return nil
		},
	}
	return a, &got
}
