package projectassistantstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type engineLimitResolver map[string]pa.ProjectScope

func (r engineLimitResolver) Resolve(_ context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	return pa.ProjectResolution{Scope: r[q.ProjectID], Directory: "/fixture", Current: true, Available: true}, nil
}

type engineLimitPeer struct {
	recoveryPeer
	requester string
	incoming  chan app.PromptRequest
	release   chan struct{}
	replies   chan string
	reset     time.Time
	calls     atomic.Int32
}

type engineLimitSession struct {
	*engineLimitPeer
	requester bool
}

func (p *engineLimitPeer) Open(_ context.Context, q app.OpenRequest, _ func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	return engineLimitSession{engineLimitPeer: p, requester: q.Bot.Key.BotID == p.requester}, nil
}

type engineLimitPending func(context.Context) (app.PromptResult, error)

func (p engineLimitPending) Wait(ctx context.Context) (app.PromptResult, error) { return p(ctx) }

func (s engineLimitSession) Send(_ context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	return engineLimitPending(func(ctx context.Context) (app.PromptResult, error) {
		if s.requester {
			if q.Turn.Origin == pa.BotReplyOrigin {
				s.replies <- q.Text
			} else {
				s.incoming <- q
				select {
				case <-s.release:
				case <-ctx.Done():
					return app.PromptResult{}, ctx.Err()
				}
			}
		} else if s.calls.Add(1) != 3 {
			return app.PromptResult{}, &app.PromptLimitFailure{NoOutput: true, Failure: &app.ProviderFailure{
				Reason: app.ProviderUsageExhausted, ResetAt: &s.reset, Cause: &pa.Failure{Code: pa.Unsupported, Field: "rpc_-32003"},
			}}
		}
		return app.PromptResult{FinalText: "Fixture reply."}, nil
	}), nil
}

func TestBotEngineLimitExchangeNotifiesOnceAndClearsOnSuccess(t *testing.T) {
	db, s, _ := testDB(t)
	requester := seed(t, s, "sender")
	targetScope := pa.ProjectScope{MachineID: requester.Key.MachineID, ProjectID: "other", CanonicalID: "other-root", Kind: pa.RepositoryProject}
	target := seedWithScope(t, s, "recipient", targetScope)
	target.Agent, target.ManageTeam, target.Version, target.Instructions.Revision = pa.Grok, true, 2, 2
	if _, err := s.Commit(testContext, app.Mutation{Bot: &target, Command: command(target.Key, pa.EditOperation, "engine"),
		ExpectedVersion: 1, Receipt: pa.Receipt{ID: "updated-engine", State: pa.EffectDelivered}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(testContext, `UPDATE project_assistant_bots SET peer_requests_in_main=1 WHERE bot=?`, target.Key.BotID); err != nil {
		t.Fatal(err)
	}
	var notifications atomic.Int32
	reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	s.Notifications.EngineLimit = func(_ context.Context, _ *sql.Tx, bot pa.Bot) error {
		if bot.Key != target.Key || bot.EngineLimit == nil || bot.EngineLimit.Code != pa.EngineQuotaExhausted || !reset.Equal(*bot.EngineLimit.ResetAt) {
			return fmt.Errorf("wrong notification destination or status: %+v", bot)
		}
		notifications.Add(1)
		return nil
	}
	p := &engineLimitPeer{requester: requester.Key.BotID, reset: reset, incoming: make(chan app.PromptRequest, 1), release: make(chan struct{}), replies: make(chan string, 4)}
	var ids atomic.Int64
	r, err := app.NewRuntime(app.RuntimeOptions{Repository: s, Memory: s, WorkBridge: p, Provider: p,
		ProjectResolver: engineLimitResolver{requester.Project.ProjectID: requester.Project, target.Project.ProjectID: target.Project},
		Clock:           time.Now, ID: func() string { return fmt.Sprintf("limit-%d", ids.Add(1)) }, ReplyLanguage: func() string { return "zh-Hant" },
		Authorize: func(_ context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
			return pa.FeatureState{Enabled: true}, recoverySource(key), nil
		}, Limits: app.RuntimeLimits{MaxBots: 2, PromptTimeout: 5 * time.Second, CleanupTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(testContext)
	if _, err = r.Submit(testContext, recoverySubmission(t, s, requester, "contact-recipient")); err != nil {
		t.Fatal(err)
	}
	var senderTurn pa.Turn
	select {
	case q := <-p.incoming:
		senderTurn = q.Turn
	case <-time.After(3 * time.Second):
		t.Fatal("requester prompt did not start")
	}
	for i, want := range []pa.ExchangeOutcome{pa.ExchangeFailed, pa.ExchangeFailed, pa.ExchangeCompleted, pa.ExchangeFailed} {
		request := pa.BotMessageRequest{IdempotencyKey: fmt.Sprint(i), TargetBotID: target.Key.BotID, Text: "Run the fixture."}
		x, err := r.Collaboration.MessageBot(testContext, senderTurn.Fence, senderTurn.ID, request)
		if err != nil {
			t.Fatal(err)
		}
		recoveryAwait(t, func() bool {
			x, err = s.Exchange(testContext, requester.Key, x.ID)
			return err == nil && x.Outcome == want
		})
		page, err := s.List(testContext, pa.ListBots{MachineID: target.Key.MachineID, Query: target.Name, PageSize: 10})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("roster has %d matching Bots: %v", len(page.Items), err)
		}
		limit := page.Items[0].Bot.EngineLimit
		if want == pa.ExchangeFailed {
			if x.Detail != string(pa.EngineQuotaExhausted) || !strings.Contains(x.Reply, "Grok 的額度已用完") ||
				!strings.Contains(x.Reply, reset.Local().Format("2006-01-02 15:04 MST")) || !strings.Contains(x.Reply, "這次請求沒有執行") ||
				limit == nil || limit.Agent != pa.Grok || limit.ResetAt == nil || !reset.Equal(*limit.ResetAt) {
				t.Fatalf("reply or roster status missing: exchange=%+v limit=%+v", x, limit)
			}
		} else if limit != nil {
			t.Fatalf("successful turn left the limit in the roster: %+v", limit)
		}
		if expected := []int32{1, 1, 1, 2}[i]; notifications.Load() != expected {
			t.Fatalf("attempt %d enqueued %d notifications, want %d", i, notifications.Load(), expected)
		}
	}
	close(p.release)
	for i := 0; i < 4; i++ {
		select {
		case reply := <-p.replies:
			if strings.Contains(reply, "part of it may already have run") ||
				strings.Contains(reply, "Outcome: unknown") ||
				i != 2 && !strings.Contains(reply, "這次請求沒有執行") {
				t.Fatalf("incorrect correlated prompt %d: %s", i, reply)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("correlated reply did not reach the requester")
		}
	}
}

func TestWorkerEngineLimitOnlyChangesTheMatchingVisibleBot(t *testing.T) {
	reset := time.Now().UTC().Add(time.Hour)
	owner := pa.Bot{Agent: pa.Grok, LoginProfile: "profile"}
	failed := pa.Turn{State: pa.TurnFailed, Fence: pa.Fence{BindingID: "attempt"}, Failure: &pa.Failure{Code: pa.EngineQuotaExhausted}}
	worker := aggregate{
		Bot:      pa.Bot{EngineLimit: &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.Codex, ResetAt: &reset}},
		Bindings: map[string]pa.ExecutionBinding{"attempt": {Agent: pa.Codex, LoginProfile: "profile"}},
	}
	applyWorkerEngineLimit(&owner, worker, failed, time.Now())
	if owner.EngineLimit != nil {
		t.Fatalf("another engine's worker changed the owner: %+v", owner.EngineLimit)
	}
	worker.Bindings["attempt"] = pa.ExecutionBinding{Agent: pa.Grok, LoginProfile: "alternate"}
	worker.Bot.EngineLimit.Agent = pa.Grok
	applyWorkerEngineLimit(&owner, worker, failed, time.Now())
	if owner.EngineLimit != nil {
		t.Fatalf("another profile's worker changed the owner: %+v", owner.EngineLimit)
	}
	worker.Bindings["attempt"] = pa.ExecutionBinding{Agent: pa.Grok, LoginProfile: "profile"}
	applyWorkerEngineLimit(&owner, worker, failed, time.Now())
	if owner.EngineLimit == nil || owner.EngineLimit.Agent != pa.Grok || !reset.Equal(*owner.EngineLimit.ResetAt) {
		t.Fatalf("matching worker limit was lost: %+v", owner.EngineLimit)
	}
	otherLimit := &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.Codex}
	current := owner.EngineLimit
	owner.EngineLimit = otherLimit
	succeeded := pa.Turn{State: pa.TurnSucceeded, Fence: failed.Fence}
	applyWorkerEngineLimit(&owner, worker, succeeded, time.Now())
	if owner.EngineLimit != otherLimit {
		t.Fatalf("matching worker success cleared a different engine's limit: %+v", owner.EngineLimit)
	}
	owner.EngineLimit = current
	applyWorkerEngineLimit(&owner, worker, succeeded, time.Now())
	if owner.EngineLimit != nil {
		t.Fatalf("matching worker success left a stale limit: %+v", owner.EngineLimit)
	}
}

func TestBotEngineLimitAppearsAndClearsInSameFenceChatEvents(t *testing.T) {
	db, repo, _ := testDB(t)
	bot := seed(t, repo, "chat-limit")
	views := newTestViews(t, db)
	q := viewQuery(bot)
	initial := readView(t, views, q)
	q.Request.Mode, q.Request.SourceEpoch, q.Request.AfterSeq = pa.ReadViewEvents, initial.SourceEpoch, initial.Head.EventFrontier
	for i, limit := range []*pa.EngineLimit{{Code: pa.EngineQuotaExhausted, Agent: bot.Agent}, nil} {
		bot.EngineLimit = limit
		cmd := command(bot.Key, pa.SendOperation, fmt.Sprintf("limit-%d", i))
		if _, err := repo.Commit(testContext, app.Mutation{Command: cmd, Bot: &bot, ExpectedVersion: bot.Version,
			Receipt: pa.Receipt{ID: cmd.IdempotencyKey, State: pa.EffectDelivered}}); err != nil {
			t.Fatal(err)
		}
		bot.Version++
		got := readView(t, views, q)
		if got.Snapshot != nil || got.Head.CurrentFence != initial.Head.CurrentFence || got.Head.BotVersion != bot.Version {
			t.Fatalf("engine limit required a new snapshot or fence: %+v", got.Head)
		}
		if limit != nil && (got.Head.EngineLimit == nil || got.Head.EngineLimit.Code != limit.Code) ||
			limit == nil && got.Head.EngineLimit != nil {
			t.Fatalf("same-fence event read got limit %+v, wanted %+v", got.Head.EngineLimit, limit)
		}
		q.Request.AfterSeq = got.Head.EventFrontier
	}
}
