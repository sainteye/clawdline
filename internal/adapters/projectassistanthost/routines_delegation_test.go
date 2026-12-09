package projectassistanthost

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestPeerRequestPausesOnlyRecipientRoutines(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 1
	var clock atomic.Int64
	clock.Store(time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC).Unix())
	f.o.Clock = func() time.Time { return time.Unix(clock.Load(), 0) }
	f.start(t)
	f.enable(t)
	sender, target := f.create(t, "sender"), f.create(t, "recipient")
	if _, err := f.send(t, target, "Set up two routines and a reminder"); err != nil {
		t.Fatal(err)
	}
	targetChat := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	targetTools := targetChat.q.Tools.(app.RoutineTools)
	for _, name := range []string{"Daily check", "Periodic cleanup"} {
		saveFixtureRoutine(t, targetTools, name)
	}
	followUp, err := targetTools.Routines(ctx, app.RoutineRequest{Action: "follow_up", IdempotencyKey: "reminder", Minutes: 120, Title: "Check the result", Content: "Check the result"})
	if err != nil {
		t.Fatal(err)
	}
	targetChat.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if _, err = f.send(t, sender, "Ask the other Bot to pause all its routines"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	foreign := saveFixtureRoutine(t, main.q.Tools.(app.RoutineTools), "Sender check")
	q := pa.BotMessageRequest{IdempotencyKey: "pause", TargetBotID: target.Key.BotID, Text: "Pause all your routines", PauseRoutines: true}
	x, err := main.q.Tools.(app.CollaborationTools).MessageBot(ctx, q)
	if err != nil || !x.MainConversation || x.RequestWorkerID != "" {
		t.Fatalf("request did not reach recipient main chat: %+v, %v", x, err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, sender.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	worker := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	list := exercisePeerPause(t, worker.q.Tools, foreign, followUp.ID)
	if !strings.Contains(prompt.Text, "enabled:false") {
		t.Fatalf("recipient had no pause instructions: %q", prompt.Text)
	}
	worker.reply <- app.PromptResult{FinalText: "Paused both routines."}
	reply := fixtureReceive(t, f.p.sessions)
	replyPrompt := fixtureReceive(t, f.p.sent)
	if replyPrompt.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("missing correlated reply: %+v", replyPrompt.Turn)
	}
	q.IdempotencyKey = "automatic-retry"
	if _, err = reply.q.Tools.(app.CollaborationTools).MessageBot(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("a reply delegated a pause without a fresh user turn: %v", err)
	}
	reply.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	verifyDelegatedPause(t, f, sender, target, foreign, followUp.ID, list.Definitions)

	clock.Add(int64(time.Hour / time.Second))
	if err = f.h.engine.Routines.TickRoutines(ctx, target.Key); err != nil {
		t.Fatal(err)
	}
	_, runs, err := f.h.store.Routines(ctx, target.Key)
	if err != nil || len(runs) != 0 {
		t.Fatalf("paused routines still queued a wake at the original due time: %+v, %v", runs, err)
	}
}

func saveFixtureRoutine(t *testing.T, tools app.RoutineTools, name string) string {
	t.Helper()
	q := app.RoutineRequest{Action: "save", IdempotencyKey: name, Name: name, Instruction: "Return a result", IntervalSeconds: 3600}
	saved, err := tools.Routines(context.Background(), q)
	if err != nil || saved.ID == "" {
		t.Fatalf("save fixture %q: %+v, %v", name, saved, err)
	}
	return saved.ID
}

func exercisePeerPause(t *testing.T, native app.NativeTools, foreign, followUp string) app.RoutineResult {
	t.Helper()
	ctx := context.Background()
	tools := native.(app.RoutineTools)
	list, err := tools.Routines(ctx, app.RoutineRequest{Action: "list"})
	if err != nil || len(list.Definitions) != 2 || len(list.FollowUps) != 0 {
		t.Fatalf("list_routines in the delegated worker: %+v, %v", list, err)
	}
	visibility := native.(app.ToolVisibility)
	if !visibility.ToolVisible("list_routines") || !visibility.ToolVisible("enable_routine") || visibility.ToolVisible("save_routine") {
		t.Fatal("pause tools are scoped incorrectly")
	}
	pause, enable := false, true
	id := list.Definitions[0].ID
	for _, q := range []app.RoutineRequest{
		{Action: "enable", ID: id, Enabled: &enable},
		{Action: "enable", ID: id},
		{Action: "delete", ID: id},
		{Action: "save", ID: id},
		{Action: "enable", ID: followUp, Enabled: &pause},
		{Action: "enable", ID: foreign, Enabled: &pause},
	} {
		q.IdempotencyKey = "denied"
		if _, err = tools.Routines(ctx, q); pa.Code(err) != pa.ScopeDenied && pa.Code(err) != pa.NotFound {
			t.Fatalf("delegation permitted %+v: %v", q, err)
		}
	}
	for _, d := range list.Definitions {
		q := app.RoutineRequest{Action: "enable", IdempotencyKey: d.ID, ID: d.ID, Enabled: &pause}
		for attempt := 0; attempt < 2; attempt++ {
			result, err := tools.Routines(ctx, q)
			if err != nil || result.ID != d.ID {
				t.Fatalf("pause attempt %d: %+v, %v", attempt, result, err)
			}
		}
	}
	return list
}

func verifyDelegatedPause(t *testing.T, f *hostFixture, sender, target pa.Bot, foreign, followUp string, before []pa.Routine) {
	t.Helper()
	defs, _, err := f.h.store.Routines(context.Background(), target.Key)
	if err != nil || len(defs) != 3 {
		t.Fatalf("recipient routines: %+v, %v", defs, err)
	}
	for _, d := range defs {
		if d.ID == followUp && d.Enabled {
			continue
		}
		found := false
		for _, old := range before {
			if d.ID == old.ID && !d.Enabled && d.Version == old.Version+1 && d.Name == old.Name &&
				d.Instruction == old.Instruction && d.NextDue.Equal(old.NextDue) && d.ConversationID == target.ConversationID {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("unexpected change to recipient routine: %+v", d)
		}
	}
	defs, _, err = f.h.store.Routines(context.Background(), sender.Key)
	if err != nil || len(defs) != 1 || defs[0].ID != foreign || !defs[0].Enabled {
		t.Fatalf("sender routines: %+v, %v", defs, err)
	}
}
