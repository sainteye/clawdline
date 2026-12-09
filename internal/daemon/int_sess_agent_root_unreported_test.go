package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessRootReminderSweepProvesLandingInItsOwnWorktree(t *testing.T) {
	for _, target := range []string{"origin/main", "running dev"} {
		t.Run(target, func(t *testing.T) {
			s, p, repo, _, base := intSessAutoCloseFixture(t)
			a, collect := intSessRootReminderFixture(t, s, p, repo)
			ctx := t.Context()
			dir := filepath.Join(s.cfg.Dir, "root-worktrees", "opener")
			if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			intSessAutoCloseGit(t, repo, "worktree", "add", "--detach", dir, base)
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
			intSessAutoCloseGit(t, repo, "commit", "--allow-empty", "-m", "Different Root's commit")
			other := intSessAutoCloseGit(t, repo, "rev-parse", "HEAD")
			intSessAutoCloseGit(t, repo, "update-ref", "refs/remotes/origin/main", other)
			intSessAutoCloseGit(t, dir, "reset", "--hard", other)
			now := time.Unix(a.BriefedAt, 0).Add(intSessWorkAutoCloseIdleLimit)
			p.s.State = session.StateWorking
			p.s.Activity = session.Activity{At: now}
			rows := []session.Session{p.s}
			s.intSessSweeps().SweepRootReminders(ctx, rows, now)
			s.broker.RecoverEffects(ctx)
			if len(*collect) > 0 {
				t.Fatalf("a reset attributed someone else's commit: %+v", *collect)
			}
			intSessAutoCloseGit(t, dir, "commit", "--allow-empty", "-m", "Root's own delivery")
			commit := intSessAutoCloseGit(t, dir, "rev-parse", "HEAD")
			if target == "origin/main" {
				intSessAutoCloseGit(t, repo, "update-ref", "refs/remotes/origin/main", commit)
			} else {
				s.SetVersion("v3.2.0-dev." + commit[:7])
			}
			s.intSessSweeps().SweepRootReminders(ctx, rows, now)
			s.intSessSweeps().SweepRootReminders(ctx, rows, now)
			s.broker.RecoverEffects(ctx)
			if len(*collect) != 1 || (*collect)[0].Conditions != model.RootUnreportedLanded ||
				(*collect)[0].Commit != commit || (*collect)[0].DevVersion != s.Version() {
				t.Fatalf("landing notices: %+v", *collect)
			}
		})
	}
}

func TestIntSessRootReminderSweepDetectsKnownIdleAndStuckOnce(t *testing.T) {
	s, p, repo, _, _ := intSessAutoCloseFixture(t)
	a, collect := intSessRootReminderFixture(t, s, p, repo)
	ctx := t.Context()
	p.s.Activity = session.Activity{At: time.Unix(a.BriefedAt, 0)}
	p.s.State = session.StateIdle
	now := p.s.Activity.At.Add(intSessWorkAutoCloseIdleLimit)
	s.intSessSweeps().SweepRootReminders(ctx, []session.Session{p.s}, p.s.Activity.At)
	s.intSessSweeps().SweepRootReminders(ctx, []session.Session{p.s}, now.Add(-time.Second))
	s.broker.RecoverEffects(ctx)
	if len(*collect) != 0 {
		t.Fatal("reported during grace")
	}
	for range 2 {
		s.intSessSweeps().SweepRootReminders(ctx, []session.Session{p.s}, now)
	}
	p.s.State = session.StateWorking
	s.intSessSweeps().SweepRootReminders(ctx, []session.Session{p.s}, p.s.Activity.At.Add(intSessRootUnreportedStuckLimit))
	s.intSessSweeps().SweepRootReminders(ctx, []session.Session{p.s}, p.s.Activity.At.Add(intSessRootUnreportedStuckLimit))
	s.broker.RecoverEffects(ctx)
	if len(*collect) != 2 {
		t.Fatalf("want one notice of each condition: %+v", *collect)
	}
	want := model.RootUnreportedIdle | model.RootUnreportedStuck
	for _, d := range *collect {
		want &^= d.Conditions
		if !strings.HasSuffix(d.Tail, "last output") || len(d.Tail) > intSessRootUnreportedTailLimit {
			t.Fatalf("unbounded or incorrect output tail: %q", d.Tail)
		}
	}
	stored, err := s.broker.Coordination.RootAssignmentByID(ctx, a.ID)
	if want != 0 || err != nil || botsvc.AssistantRootLink(stored).State != "executing" {
		t.Fatalf("conditions or work state: %v, %+v, %v", want, stored, err)
	}
}

func intSessRootReminderFixture(t *testing.T, s *Server, p *intSessPane, repo string) (model.RootAssignment, *[]botsvc.RootReminder) {
	t.Helper()
	a := intSessBotRootFor(t, s, p, p.s.ID, "40000000-0000-4000-8000-000000000009")
	a.ProjectDir = repo
	a.BotOwner.Command.Key = a.BotOwner.Fence.Key
	p.s.Observation.Freshness = session.FreshnessCurrent
	// Match the real inventory, which has a PID but no expected start.
	a.BriefedAt = ownrecords.ProcessStart(p.s.PID).Unix()
	if _, err := proposalstore.NewHandover(s.store.DB()).UpdateOpened(t.Context(), ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		o.Record, _ = json.Marshal(a)
		return &o, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	s.ext.sessionFeatures.SessionTail = func(session.Session) (transcript.Page, error) {
		return transcript.Page{Entries: []transcript.Entry{{Kind: transcript.KindAssistant, Text: strings.Repeat("輸", intSessRootUnreportedTailLimit) + " last output"}}}, nil
	}
	var got []botsvc.RootReminder
	s.broker.Ledger.Clock = func() time.Time { return time.Now().Add(intSessWorkAutoCloseIdleLimit) }
	s.broker.Bots.AssistantBridge = &botsvc.AssistantBridgeFuncs{
		OnRootReminded: func(_ context.Context, d botsvc.RootReminder, owner model.RootBotOwner) error {
			if owner.Fence != a.BotOwner.Fence {
				t.Errorf("reminder used another owner: %+v", owner)
			}
			got = append(got, d)
			return nil
		},
	}
	return a, &got
}
