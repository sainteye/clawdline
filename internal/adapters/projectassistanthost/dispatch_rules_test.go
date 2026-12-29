package projectassistanthost

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type dispatchOutcome struct {
	link pa.WorkLink
	err  error
}

func startAskingBot(t *testing.T) *nativeFixture {
	t.Helper()
	return startNative(t, func(f *hostFixture) {
		f.o.Projects = leadDispatchResolver{fixtureResolver: fixtureResolver{f}}
	})
}

func dispatchToProject(n *nativeFixture, key string) <-chan dispatchOutcome {
	done := make(chan dispatchOutcome, 1)
	go func() {
		link, err := n.tools.DispatchToProject(context.Background(), key, "Keep draft messages after reconnecting", "Change only a.go in the isolated worktree.", []string{"a.go"}, "fixture-repository")
		done <- dispatchOutcome{link, err}
	}()
	return done
}

func dispatchCards(t *testing.T, n *nativeFixture) []pa.PermissionOffer {
	t.Helper()
	x, err := n.f.h.store.Export(context.Background(), n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	var out []pa.PermissionOffer
	for _, p := range x.Permissions {
		if strings.HasPrefix(p.ID, app.DispatchPermissionPrefix) {
			out = append(out, p)
		}
	}
	return out
}

func awaitDispatchCard(t *testing.T, n *nativeFixture, count int) pa.PermissionOffer {
	t.Helper()
	var pending pa.PermissionOffer
	fixtureEventually(t, func() bool {
		cards := dispatchCards(t, n)
		for _, card := range cards {
			if card.State == pa.PermissionPending {
				pending = card
			}
		}
		return len(cards) == count && pending.ID != ""
	})
	return pending
}

func answerDispatchCard(t *testing.T, n *nativeFixture, card pa.PermissionOffer, option string) {
	t.Helper()
	s, err := n.f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	command := pa.Command{Key: n.bot.Key, Operation: pa.AnswerOperation, IdempotencyKey: "answer-" + card.ID}
	if _, err = s.Answer(context.Background(), command, pa.PermissionAnswer{Fence: card.Fence, TurnID: card.TurnID, OfferID: card.ID, OptionID: option}); err != nil {
		t.Fatal(err)
	}
}

func receiveDispatch(t *testing.T, done <-chan dispatchOutcome) dispatchOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(8 * time.Second):
		t.Fatal("dispatch did not finish")
		return dispatchOutcome{}
	}
}

func TestNonLeadProjectDispatchSucceedsDirectlyWithoutACard(t *testing.T) {
	n := startAskingBot(t)
	out := receiveDispatch(t, dispatchToProject(n, "cross-project"))
	if out.err != nil || out.link.TaskID == "" {
		t.Fatalf("direct cross-project dispatch failed: %+v", out)
	}
	if len(dispatchCards(t, n)) != 0 {
		t.Fatalf("unexpected cross-project permission card: %d", len(dispatchCards(t, n)))
	}
	// The same key replays the accepted task without creating another.
	again, err := n.tools.DispatchToProject(context.Background(), "cross-project", "Keep draft messages after reconnecting", "Change only a.go in the isolated worktree.", []string{"a.go"}, "fixture-repository")
	waitHostChildOpening(t, n.f.rawBroker, out.link.TaskID)
	if err != nil || again.TaskID != out.link.TaskID || len(dispatchCards(t, n)) != 0 || n.f.launcher.calls.Load() != 1 {
		t.Fatalf("resend: %+v %v cards=%d", again, err, len(dispatchCards(t, n)))
	}
	second := receiveDispatch(t, dispatchToProject(n, "cross-project-2"))
	if second.err != nil || second.link.TaskID == "" || second.link.TaskID == out.link.TaskID {
		t.Fatalf("second cross-project dispatch: %+v", second)
	}
	waitHostChildOpening(t, n.f.rawBroker, second.link.TaskID)
}

func TestReadOnlyCrossProjectDispatchSucceedsDirectly(t *testing.T) {
	n := startAskingBot(t)
	link, err := n.tools.DispatchToProject(context.Background(), "read-only", "Review the documentation inventory", "Read the documentation only.", []string{}, "fixture-repository")
	if err != nil || link.TaskID == "" {
		t.Fatalf("read-only cross-project dispatch: %+v %v", link, err)
	}
	if len(dispatchCards(t, n)) != 0 {
		t.Fatalf("unexpected card for read-only cross-project dispatch")
	}
	waitHostChildOpening(t, n.f.rawBroker, link.TaskID)
}

func TestSavedDispatchRuleRemainsVisibleAndRevocable(t *testing.T) {
	n := startAskingBot(t)
	ctx := context.Background()
	if err := saveDispatchRule(ctx, n.f.h.o.Database, n.bot.Key, pa.ProjectResolution{Scope: n.f.scope, Directory: n.f.repo}); err != nil {
		t.Fatal(err)
	}
	s, err := n.f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	rules, err := s.Rules(ctx, n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	var saved []pa.PermissionRule
	for _, rule := range rules {
		if isDispatchRule(rule) {
			saved = append(saved, rule)
		}
	}
	if len(saved) != 1 || saved[0].Behavior != "allow" || !strings.Contains(saved[0].Rule, filepath.Base(n.f.repo)) {
		t.Fatalf("rule not visible: %+v", rules)
	}
	if err = s.RemoveRule(ctx, pa.Command{Key: n.bot.Key, Operation: pa.RuleRemoveOperation, IdempotencyKey: "remove-dispatch-rule"}, saved[0]); err != nil {
		t.Fatal(err)
	}
	if left, err := dispatchRules(ctx, n.f.h.o.Database, n.bot.Key); err != nil || len(left) != 0 {
		t.Fatalf("revoked rule remains: %v %v", left, err)
	}
}

func TestOnlyADirectUserTurnMayAskForProjectDispatch(t *testing.T) {
	room := pa.Turn{ID: "t", Origin: pa.UserOrigin, Room: &pa.RoomTicket{}}
	network := pa.Turn{ID: "t", Origin: pa.UserOrigin, Network: &pa.NetworkWork{}}
	routine := pa.Turn{ID: "t", Origin: pa.UserOrigin, RoutineRunID: "run"}
	for name, turn := range map[string]pa.Turn{"room": room, "network": network, "routine": routine, "none": {}} {
		if directUserTurn(turn) {
			t.Fatalf("%s turn may ask the person", name)
		}
	}
	if !directUserTurn(pa.Turn{ID: "t", Origin: pa.UserOrigin}) {
		t.Fatal("a direct turn cannot ask")
	}
}
