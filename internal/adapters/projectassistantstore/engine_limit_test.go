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

type engineLimitLoginProfiles struct{}

func (engineLimitLoginProfiles) List(context.Context, pa.Agent) ([]pa.LoginProfile, error) {
	return nil, nil
}
func (engineLimitLoginProfiles) Apply(context.Context, pa.LoginProfileAction, func(context.Context) error) (pa.LoginProfile, error) {
	return pa.LoginProfile{}, nil
}
func (engineLimitLoginProfiles) WithSelection(_ context.Context, _ pa.Bot, fn func() error) error {
	return fn()
}
func (engineLimitLoginProfiles) Acquire(context.Context, pa.Bot) ([]string, func(), error) {
	return nil, func() {}, nil
}
func (engineLimitLoginProfiles) Quarantine(context.Context, pa.Bot) error { return nil }
func (engineLimitLoginProfiles) Suspend(context.Context) error            { return nil }
func (engineLimitLoginProfiles) Close(context.Context) error              { return nil }
func (engineLimitLoginProfiles) CheckProject(string) error                { return nil }

func TestServiceEditClearsEngineLimitOnAgentAndLoginProfileSwitch(t *testing.T) {
	db, repo, _ := testDB(t)
	views := newTestViews(t, db)
	bot := seed(t, repo, "switch-limited")
	bot.Agent = pa.Grok
	bot.Version = 2
	bot.Instructions.Revision = 2
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &bot,
		Command:         command(bot.Key, pa.EditOperation, "seed-grok"),
		ExpectedVersion: 1,
		Receipt:         pa.Receipt{ID: "seed-grok", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	bot.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.Grok}
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &bot,
		Command:         command(bot.Key, pa.SendOperation, "seed-limit"),
		ExpectedVersion: bot.Version,
		Receipt:         pa.Receipt{ID: "seed-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	bot, err := repo.Bot(testContext, bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	if bot.EngineLimit == nil {
		t.Fatal("precondition failed: seeded Bot lost EngineLimit")
	}

	var ids atomic.Int64
	resolver := engineLimitResolver{bot.Project.ProjectID: bot.Project}
	peer := &engineLimitPeer{}
	rt, err := app.NewRuntime(app.RuntimeOptions{
		Repository:      repo,
		Memory:          repo,
		WorkBridge:      peer,
		Provider:        peer,
		ProjectResolver: resolver,
		Clock:           time.Now,
		ID:              func() string { return fmt.Sprintf("rt-%d", ids.Add(1)) },
		Authorize: func(_ context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
			return pa.FeatureState{Enabled: true}, recoverySource(key), nil
		},
		Limits: app.RuntimeLimits{MaxBots: 1, PromptTimeout: 5 * time.Second, CleanupTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(testContext)

	svc, err := app.NewService(app.ServiceOptions{
		Repository:    repo,
		Memory:        repo,
		Events:        repo,
		Runtime:       rt,
		Projects:      resolver,
		LoginProfiles: engineLimitLoginProfiles{},
		Authorize: func(_ context.Context, key pa.BotKey, _ bool) (app.Authority, error) {
			return app.Authority{
				PrincipalID:           "person",
				ReaderID:              "person",
				AuthorizationRevision: "rev-1",
				Feature:               pa.FeatureState{Enabled: true},
				Source:                recoverySource(key),
			}, nil
		},
		Clock: time.Now,
		ID:    func() string { return fmt.Sprintf("svc-%d", ids.Add(1)) },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Renaming without changing Agent or LoginProfile must succeed and preserve EngineLimit.
	renamed, _, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "rename-limited"), pa.EditBot{
		ExpectedVersion: bot.Version,
		Name:            bot.Name + " v2",
		Appearance:      bot.Appearance,
		Instructions:    bot.Instructions.Text,
	})
	if err != nil {
		t.Fatalf("Edit renaming limited Bot failed: %v", err)
	}
	if renamed.EngineLimit == nil || renamed.EngineLimit.Code != pa.EngineQuotaExhausted {
		t.Fatalf("rename should keep EngineLimit, got %+v", renamed.EngineLimit)
	}

	// Switching Agent while EngineLimit is set must succeed and clear EngineLimit in both stored Bot and BotUpdated event.
	updated, receipt, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "switch-to-codex"), pa.EditBot{
		ExpectedVersion: renamed.Version,
		Name:            renamed.Name,
		Appearance:      renamed.Appearance,
		Instructions:    renamed.Instructions.Text,
		Agent:           pa.Codex,
	})
	if err != nil {
		t.Fatalf("Edit switching Agent from Grok to Codex failed: %v", err)
	}
	if updated.Agent != pa.Codex || updated.EngineLimit != nil {
		t.Fatalf("unexpected updated Bot after Agent switch: agent=%q limit=%+v", updated.Agent, updated.EngineLimit)
	}
	stored, err := repo.Bot(testContext, bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Agent != pa.Codex || stored.EngineLimit != nil {
		t.Fatalf("unexpected stored Bot after Agent switch: agent=%q limit=%+v", stored.Agent, stored.EngineLimit)
	}
	events, err := repo.Read(testContext, pa.EventQuery{Key: bot.Key, AfterSeq: receipt.EventSeq - 1, PageSize: 10})
	if err != nil || len(events.Items) == 0 || events.Items[0].Bot == nil || events.Items[0].Bot.Bot.EngineLimit != nil {
		t.Fatalf("BotUpdated event missing or kept stale EngineLimit: events=%+v err=%v", events.Items, err)
	}

	// Re-apply an EngineLimit on Codex, then verify switching LoginProfile clears it too.
	stored.EngineLimit = &pa.EngineLimit{Code: pa.EngineRateLimited, Agent: pa.Codex}
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &stored,
		Command:         command(bot.Key, pa.SendOperation, "codex-limit"),
		ExpectedVersion: stored.Version,
		Receipt:         pa.Receipt{ID: "codex-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	stored.Version++

	nextProfile := "0123456789abcdef0123456789abcdef"
	switchedProfile, _, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "switch-login-profile"), pa.EditBot{
		ExpectedVersion: stored.Version,
		Name:            stored.Name,
		Appearance:      stored.Appearance,
		Instructions:    stored.Instructions.Text,
		LoginProfile:    &nextProfile,
	})
	if err != nil {
		t.Fatalf("Edit switching LoginProfile failed: %v", err)
	}
	if switchedProfile.LoginProfile != nextProfile || switchedProfile.EngineLimit != nil {
		t.Fatalf("unexpected Bot after LoginProfile switch: profile=%q limit=%+v", switchedProfile.LoginProfile, switchedProfile.EngineLimit)
	}

	// Re-apply an EngineLimit on the custom profile, then verify switching back to default login clears it too.
	switchedProfile.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.Codex}
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &switchedProfile,
		Command:         command(bot.Key, pa.SendOperation, "codex-work-limit"),
		ExpectedVersion: switchedProfile.Version,
		Receipt:         pa.Receipt{ID: "codex-work-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	switchedProfile.Version++

	defaultProfile := ""
	backToDefault, _, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "switch-default-login"), pa.EditBot{
		ExpectedVersion: switchedProfile.Version,
		Name:            switchedProfile.Name,
		Appearance:      switchedProfile.Appearance,
		Instructions:    switchedProfile.Instructions.Text,
		LoginProfile:    &defaultProfile,
	})
	if err != nil {
		t.Fatalf("Edit switching back to default LoginProfile failed: %v", err)
	}
	if backToDefault.LoginProfile != "" || backToDefault.EngineLimit != nil {
		t.Fatalf("unexpected Bot after switching back to default LoginProfile: profile=%q limit=%+v", backToDefault.LoginProfile, backToDefault.EngineLimit)
	}

	// Rebase path (matching modern BotSettings.tsx sending Base): draft opened before an EngineLimit landed.
	base := &pa.EditBase{
		Name:              backToDefault.Name,
		Appearance:        backToDefault.Appearance,
		Instructions:      backToDefault.Instructions.Text,
		Agent:             backToDefault.Agent,
		PermissionPolicy:  backToDefault.PermissionPolicy,
		Mode:              backToDefault.Mode,
		RuntimeSettings:   backToDefault.RuntimeSettings,
		LoginProfile:      backToDefault.LoginProfile,
		Extensions:        backToDefault.Extensions,
		FallbackAgents:    backToDefault.FallbackAgents.Agents(),
		FallbackSteps:     backToDefault.FallbackSteps.Steps(),
		Notify:            backToDefault.Notify,
		ReplyInput:        backToDefault.ReplyInput,
		BackgroundThreads: backToDefault.BackgroundThreads,
		ManageTeam:        backToDefault.ManageTeam,
	}
	staleVersion := backToDefault.Version
	backToDefault.EngineLimit = &pa.EngineLimit{Code: pa.EngineRateLimited, Agent: pa.Codex}
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &backToDefault,
		Command:         command(bot.Key, pa.SendOperation, "rebase-limit"),
		ExpectedVersion: backToDefault.Version,
		Receipt:         pa.Receipt{ID: "rebase-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}

	rebasedSwitch, rebasedReceipt, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "rebase-switch-claude"), pa.EditBot{
		ExpectedVersion: staleVersion,
		Name:            base.Name,
		Appearance:      base.Appearance,
		Instructions:    base.Instructions,
		Agent:           pa.ClaudeCode,
		Base:            base,
	})
	if err != nil {
		t.Fatalf("Edit with stale Base switching Agent failed: %v", err)
	}
	if rebasedSwitch.Agent != pa.ClaudeCode || rebasedSwitch.EngineLimit != nil {
		t.Fatalf("unexpected Bot after rebased Agent switch: agent=%q limit=%+v", rebasedSwitch.Agent, rebasedSwitch.EngineLimit)
	}
	rebasedEvents, err := repo.Read(testContext, pa.EventQuery{Key: bot.Key, AfterSeq: rebasedReceipt.EventSeq - 1, PageSize: 10})
	if err != nil || len(rebasedEvents.Items) != 1 || rebasedEvents.Items[0].Kind != pa.BotUpdated || rebasedEvents.Items[0].Seq != rebasedReceipt.EventSeq ||
		rebasedEvents.Items[0].Bot == nil || rebasedEvents.Items[0].Bot.Bot.Agent != pa.ClaudeCode || rebasedEvents.Items[0].Bot.Bot.EngineLimit != nil {
		t.Fatalf("rebased BotUpdated event mismatch: events=%+v err=%v", rebasedEvents.Items, err)
	}
	head := readView(t, views, viewQuery(rebasedSwitch)).Head
	if head.EngineLimit != nil {
		t.Fatalf("ReadView.Head kept stale EngineLimit after rebased switch: %+v", head.EngineLimit)
	}
	roster, err := repo.List(testContext, pa.ListBots{MachineID: bot.Key.MachineID, Query: rebasedSwitch.Name, PageSize: 10})
	if err != nil || len(roster.Items) != 1 || roster.Items[0].Bot.Agent != pa.ClaudeCode || roster.Items[0].Bot.EngineLimit != nil {
		t.Fatalf("roster projection mismatch after rebased switch: items=%+v err=%v", roster.Items, err)
	}

	// If another writer already switched to the same Agent and that Agent then hit a limit,
	// a stale draft requesting the same Agent must keep the new Agent's EngineLimit.
	rebasedSwitch.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode}
	if _, err := repo.Commit(testContext, app.Mutation{
		Bot:             &rebasedSwitch,
		Command:         command(bot.Key, pa.SendOperation, "claude-limit"),
		ExpectedVersion: rebasedSwitch.Version,
		Receipt:         pa.Receipt{ID: "claude-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	sameTarget, _, err := svc.Edit(testContext, command(bot.Key, pa.EditOperation, "rebase-same-target-agent"), pa.EditBot{
		ExpectedVersion: staleVersion,
		Name:            base.Name + " updated",
		Appearance:      base.Appearance,
		Instructions:    base.Instructions,
		Agent:           pa.ClaudeCode,
		Base:            base,
	})
	if err != nil {
		t.Fatalf("Edit with stale Base agreeing on already-switched Agent failed: %v", err)
	}
	if sameTarget.Agent != pa.ClaudeCode || sameTarget.EngineLimit == nil || sameTarget.EngineLimit.Agent != pa.ClaudeCode {
		t.Fatalf("rebased edit to already-active Agent should preserve new Agent EngineLimit: agent=%q limit=%+v", sameTarget.Agent, sameTarget.EngineLimit)
	}
}

type liveLimitProvider struct {
	recoveryPeer
	started chan struct {
		q    app.PromptRequest
		sink func(context.Context, app.ProtocolEvent) error
	}
	release chan struct {
		res app.PromptResult
		err error
	}
}

type liveLimitSession struct {
	*liveLimitProvider
	sink func(context.Context, app.ProtocolEvent) error
}

func (p *liveLimitProvider) Open(_ context.Context, _ app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	return liveLimitSession{liveLimitProvider: p, sink: sink}, nil
}

func (s liveLimitSession) Send(_ context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	return engineLimitPending(func(ctx context.Context) (app.PromptResult, error) {
		s.started <- struct {
			q    app.PromptRequest
			sink func(context.Context, app.ProtocolEvent) error
		}{q: q, sink: s.sink}
		select {
		case out := <-s.release:
			return out.res, out.err
		case <-ctx.Done():
			return app.PromptResult{}, ctx.Err()
		}
	}), nil
}

func TestBotEngineLimitClearsImmediatelyOnMidTurnActivityAndPeers(t *testing.T) {
	db, s, _ := testDB(t)
	views, err := NewReadViews(db)
	if err != nil {
		t.Fatal(err)
	}
	seedLimited := func(id string, agent pa.Agent, profile string) pa.Bot {
		t.Helper()
		b := seed(t, s, id)
		b.Agent, b.LoginProfile = agent, profile
		b.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: agent}
		if agent != pa.ClaudeCode {
			b.Instructions.Revision = 2
		}
		if _, err := s.Commit(testContext, app.Mutation{
			Bot:             &b,
			Command:         command(b.Key, pa.EditOperation, "seed-limit-"+id),
			ExpectedVersion: b.Version,
			Receipt:         pa.Receipt{ID: "seed-limit-" + id, State: pa.EffectDelivered},
		}); err != nil {
			t.Fatal(err)
		}
		got, err := s.Bot(testContext, b.Key)
		if err != nil {
			t.Fatal(err)
		}
		// ApplyMutation clears EngineLimit when Agent or LoginProfile changes; re-apply it after setup.
		if got.EngineLimit == nil {
			got.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: agent}
			if _, err := s.Commit(testContext, app.Mutation{
				Bot:             &got,
				Command:         command(got.Key, pa.SendOperation, "reapply-limit-"+id),
				ExpectedVersion: got.Version,
				Receipt:         pa.Receipt{ID: "reapply-limit-" + id, State: pa.EffectDelivered},
			}); err != nil {
				t.Fatal(err)
			}
			got, err = s.Bot(testContext, b.Key)
			if err != nil {
				t.Fatal(err)
			}
		}
		if got.EngineLimit == nil {
			t.Fatalf("precondition failed: %s has nil EngineLimit", id)
		}
		return got
	}

	active := seedLimited("active", pa.ClaudeCode, "")
	samePeer := seedLimited("same-peer", pa.ClaudeCode, "")
	otherProfile := seedLimited("other-profile", pa.ClaudeCode, "secondary")
	otherAgent := seedLimited("other-agent", pa.Codex, "")

	p := &liveLimitProvider{
		started: make(chan struct {
			q    app.PromptRequest
			sink func(context.Context, app.ProtocolEvent) error
		}, 2),
		release: make(chan struct {
			res app.PromptResult
			err error
		}, 2),
	}
	var ids atomic.Int64
	r, err := app.NewRuntime(app.RuntimeOptions{
		Repository:      s,
		Memory:          s,
		WorkBridge:      p,
		Provider:        p,
		ProjectResolver: engineLimitResolver{active.Project.ProjectID: active.Project},
		Clock:           time.Now,
		ID:              func() string { return fmt.Sprintf("live-limit-%d", ids.Add(1)) },
		Authorize: func(_ context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
			return pa.FeatureState{Enabled: true}, recoverySource(key), nil
		},
		Limits: app.RuntimeLimits{MaxBots: 4, PromptTimeout: 5 * time.Second, CleanupTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(testContext)

	if _, err := r.Submit(testContext, recoverySubmission(t, s, active, "resume-active")); err != nil {
		t.Fatal(err)
	}
	started := <-p.started

	// ToolDiscovery must not clear EngineLimit.
	if err := started.sink(testContext, app.ProtocolEvent{
		ID:            "discover-1",
		Fence:         started.q.Turn.Fence,
		TurnID:        started.q.Turn.ID,
		Trace:         &pa.Trace{TurnID: started.q.Turn.ID, Category: "tool_activity", Text: "discover"},
		ToolDiscovery: true,
	}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Bot(testContext, active.Key); err != nil || b.EngineLimit == nil {
		t.Fatalf("ToolDiscovery cleared EngineLimit prematurely: bot=%+v err=%v", b, err)
	}

	activeWake, closeActiveWake, err := s.SubscribeChat(active.Key, active.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	defer closeActiveWake()
	peerWake, closePeerWake, err := s.SubscribeChat(samePeer.Key, samePeer.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	defer closePeerWake()

	rosterCursor := rosterRead(t, views, rosterQuery()).Frame.Cursor

	// Bare agent_message_chunk must not clear EngineLimit prematurely, because
	// a provider can stream an error line right before a terminal quota error.
	if err := started.sink(testContext, app.ProtocolEvent{
		ID:     "chunk-1",
		Fence:  started.q.Turn.Fence,
		TurnID: started.q.Turn.ID,
		Trace:  &pa.Trace{ID: "seg-1", TurnID: started.q.Turn.ID, Category: "agent_message_chunk", Text: "You've hit your limit."},
	}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Bot(testContext, active.Key); err != nil || b.EngineLimit == nil {
		t.Fatalf("bare agent_message_chunk cleared EngineLimit prematurely: bot=%+v err=%v", b, err)
	}
	if b, err := s.Bot(testContext, samePeer.Key); err != nil || b.EngineLimit == nil {
		t.Fatalf("bare agent_message_chunk cleared peer EngineLimit prematurely: bot=%+v err=%v", b, err)
	}

	// Real mid-turn execution activity (tool_call) immediately clears EngineLimit on both self and same-login peer.
	if err := started.sink(testContext, app.ProtocolEvent{
		ID:     "tool-1",
		Fence:  started.q.Turn.Fence,
		TurnID: started.q.Turn.ID,
		Trace:  &pa.Trace{ID: "tool-1", TurnID: started.q.Turn.ID, Category: "tool_call", Text: "inspect"},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-activeWake:
	case <-time.After(time.Second):
		t.Fatal("clearing EngineLimit on TraceUpdated did not wake active Bot chat")
	}
	select {
	case <-peerWake:
	case <-time.After(time.Second):
		t.Fatal("clearing peer EngineLimit did not wake same-login peer chat")
	}

	if head := readView(t, views, viewQuery(active)).Head; head.EngineLimit != nil {
		t.Fatalf("active Bot ReadView.Head kept stale EngineLimit mid-turn: %+v", head.EngineLimit)
	}
	if head := readView(t, views, viewQuery(samePeer)).Head; head.EngineLimit != nil {
		t.Fatalf("same-login peer ReadView.Head kept stale EngineLimit: %+v", head.EngineLimit)
	}
	if got := rosterSince(t, views, &rosterCursor, samePeer.Key, "peer limit cleared"); got.Bot.EngineLimit != nil {
		t.Fatalf("same-login peer roster row kept stale EngineLimit: %+v", got.Bot.EngineLimit)
	}
	if head := readView(t, views, viewQuery(otherProfile)).Head; head.EngineLimit == nil {
		t.Fatal("different LoginProfile Bot lost its EngineLimit")
	}
	if head := readView(t, views, viewQuery(otherAgent)).Head; head.EngineLimit == nil {
		t.Fatal("different Agent Bot lost its EngineLimit")
	}

	// Even if this turn ends without TurnSucceeded (e.g. non-limit failure), EngineLimit stays cleared.
	p.release <- struct {
		res app.PromptResult
		err error
	}{err: context.DeadlineExceeded}
	recoveryAwait(t, func() bool {
		turn, err := s.Turn(testContext, active.Key, started.q.Turn.ID)
		return err == nil && turn.State == pa.TurnUnknown
	})
	if b, err := s.Bot(testContext, active.Key); err != nil || b.EngineLimit != nil {
		t.Fatalf("EngineLimit reappeared after non-limit unknown end: %+v err=%v", b.EngineLimit, err)
	}

	// Re-seed EngineLimit on samePeer only, then finish a turn on active with no mid-turn events:
	// TurnSucceeded must also clear samePeer and wake its chat and roster.
	samePeerNow, err := s.Bot(testContext, samePeer.Key)
	if err != nil {
		t.Fatal(err)
	}
	samePeerNow.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode}
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:             &samePeerNow,
		Command:         command(samePeer.Key, pa.SendOperation, "reseed-peer-limit"),
		ExpectedVersion: samePeerNow.Version,
		Receipt:         pa.Receipt{ID: "reseed-peer-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	// Drain any pending wakeup before starting the second turn.
	select {
	case <-peerWake:
	default:
	}
	rosterCursor = rosterRead(t, views, rosterQuery()).Frame.Cursor

	if _, err := r.Submit(testContext, recoverySubmission(t, s, active, "succeed-without-stream")); err != nil {
		t.Fatal(err)
	}
	started2 := <-p.started
	p.release <- struct {
		res app.PromptResult
		err error
	}{res: app.PromptResult{FinalText: "Done."}}
	recoveryAwait(t, func() bool {
		turn, err := s.Turn(testContext, active.Key, started2.q.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	select {
	case <-peerWake:
	case <-time.After(time.Second):
		t.Fatal("TurnSucceeded on active Bot did not wake same-login peer chat")
	}
	if got := rosterSince(t, views, &rosterCursor, samePeer.Key, "peer limit cleared on finish"); got.Bot.EngineLimit != nil {
		t.Fatalf("same-login peer roster row kept stale EngineLimit after sibling TurnSucceeded: %+v", got.Bot.EngineLimit)
	}
}

func TestStreamedMessageChunkBeforeQuotaErrorDoesNotClearPeersOrReNotify(t *testing.T) {
	_, s, _ := testDB(t)
	active := seed(t, s, "active-stream-limit")
	samePeer := seed(t, s, "peer-stream-limit")
	reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	for _, b := range []pa.Bot{active, samePeer} {
		b.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode, LoginProfile: pa.EngineLimitProfile(""), ResetAt: &reset}
		if _, err := s.Commit(testContext, app.Mutation{
			Bot:             &b,
			Command:         command(b.Key, pa.SendOperation, "seed-stream-limit-"+b.Key.BotID),
			ExpectedVersion: b.Version,
			Receipt:         pa.Receipt{ID: "seed-stream-limit-" + b.Key.BotID, State: pa.EffectDelivered},
		}); err != nil {
			t.Fatal(err)
		}
	}
	var notifications atomic.Int32
	s.Notifications.EngineLimit = func(_ context.Context, _ *sql.Tx, _ pa.Bot) error {
		notifications.Add(1)
		return nil
	}
	p := &liveLimitProvider{
		started: make(chan struct {
			q    app.PromptRequest
			sink func(context.Context, app.ProtocolEvent) error
		}, 1),
		release: make(chan struct {
			res app.PromptResult
			err error
		}, 1),
	}
	var ids atomic.Int64
	r, err := app.NewRuntime(app.RuntimeOptions{
		Repository:      s,
		Memory:          s,
		WorkBridge:      p,
		Provider:        p,
		ProjectResolver: engineLimitResolver{active.Project.ProjectID: active.Project},
		Clock:           time.Now,
		ID:              func() string { return fmt.Sprintf("stream-limit-%d", ids.Add(1)) },
		Authorize: func(_ context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
			return pa.FeatureState{Enabled: true}, recoverySource(key), nil
		},
		Limits: app.RuntimeLimits{MaxBots: 2, PromptTimeout: 5 * time.Second, CleanupTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(testContext)

	if _, err := r.Submit(testContext, recoverySubmission(t, s, active, "retry-while-limited")); err != nil {
		t.Fatal(err)
	}
	started := <-p.started
	if err := started.sink(testContext, app.ProtocolEvent{
		ID:     "err-chunk",
		Fence:  started.q.Turn.Fence,
		TurnID: started.q.Turn.ID,
		Trace:  &pa.Trace{ID: "seg-err", TurnID: started.q.Turn.ID, Category: "agent_message_chunk", Text: "Usage limit reached."},
	}); err != nil {
		t.Fatal(err)
	}
	p.release <- struct {
		res app.PromptResult
		err error
	}{err: &app.PromptLimitFailure{NoOutput: false, Failure: &app.ProviderFailure{
		Reason: app.ProviderUsageExhausted, ResetAt: &reset, Cause: &pa.Failure{Code: pa.Unsupported, Field: "prompt_limit"},
	}}}
	recoveryAwait(t, func() bool {
		turn, err := s.Turn(testContext, active.Key, started.q.Turn.ID)
		return err == nil && turn.State == pa.TurnUnknown
	})
	if notifications.Load() != 0 {
		t.Fatalf("same-period quota failure after agent_message_chunk re-notified %d times", notifications.Load())
	}
	if b, err := s.Bot(testContext, samePeer.Key); err != nil || b.EngineLimit == nil {
		t.Fatalf("peer Bot lost EngineLimit after sibling failed with quota error: bot=%+v err=%v", b, err)
	}
}

func TestFallbackProfileEngineLimitMatchesRecordedIdentity(t *testing.T) {
	_, s, _ := testDB(t)
	// Bot has primary (ClaudeCode, "work") and a recorded limit on fallback (ClaudeCode, "").
	primaryWork := seed(t, s, "primary-work")
	primaryWork.LoginProfile = "work"
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:             &primaryWork,
		Command:         command(primaryWork.Key, pa.EditOperation, "set-work-profile"),
		ExpectedVersion: primaryWork.Version,
		Receipt:         pa.Receipt{ID: "set-work-profile", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	primaryWork, err := s.Bot(testContext, primaryWork.Key)
	if err != nil {
		t.Fatal(err)
	}
	primaryWork.EngineLimit = &pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode, LoginProfile: pa.EngineLimitProfile("")}
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:             &primaryWork,
		Command:         command(primaryWork.Key, pa.SendOperation, "seed-fallback-limit"),
		ExpectedVersion: primaryWork.Version,
		Receipt:         pa.Receipt{ID: "seed-fallback-limit", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	// Another Bot runs on primary ("work"): clearing ("claude", "work") must NOT clear primaryWork's ("claude", "") limit.
	otherWork := seed(t, s, "other-work")
	otherWork.LoginProfile = "work"
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:             &otherWork,
		Command:         command(otherWork.Key, pa.EditOperation, "set-other-work"),
		ExpectedVersion: otherWork.Version,
		Receipt:         pa.Receipt{ID: "set-other-work", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	otherWork, err = s.Bot(testContext, otherWork.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:                     &otherWork,
		ClearEngineLimitAgent:   pa.ClaudeCode,
		ClearEngineLimitProfile: "work",
		Command:                 command(otherWork.Key, pa.SendOperation, "work-recovered"),
		ExpectedVersion:         otherWork.Version,
		Receipt:                 pa.Receipt{ID: "work-recovered", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Bot(testContext, primaryWork.Key); err != nil || got.EngineLimit == nil {
		t.Fatalf("work profile recovery cleared default-profile fallback EngineLimit: bot=%+v err=%v", got, err)
	}
	// A Bot running on default profile ("") recovers: this MUST clear primaryWork's ("claude", "") fallback limit.
	defaultBot := seed(t, s, "default-bot")
	if _, err := s.Commit(testContext, app.Mutation{
		Bot:                     &defaultBot,
		ClearEngineLimitAgent:   pa.ClaudeCode,
		ClearEngineLimitProfile: "",
		Command:                 command(defaultBot.Key, pa.SendOperation, "default-recovered"),
		ExpectedVersion:         defaultBot.Version,
		Receipt:                 pa.Receipt{ID: "default-recovered", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Bot(testContext, primaryWork.Key); err != nil || got.EngineLimit != nil {
		t.Fatalf("default profile recovery did not clear recorded default-profile fallback EngineLimit: bot=%+v err=%v", got, err)
	}
}
