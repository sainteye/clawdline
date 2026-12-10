package projectassistant

import (
	"context"
	"strings"
	"sync"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type hookSteerTestSession struct {
	*runtimeSession
	mu     sync.Mutex
	puller func(context.Context) ([]PromptRequest, error)
}

func (s *hookSteerTestSession) SupportsSteering(images bool) bool { return !images }
func (s *hookSteerTestSession) UsesHookSteering() bool            { return true }
func (s *hookSteerTestSession) SetSteerPuller(fn func(context.Context) ([]PromptRequest, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puller = fn
}
func (s *hookSteerTestSession) Steer(context.Context, PromptRequest) (SteerOutcome, error) {
	return "", SteerRefused(runtimeFailure(pa.Unsupported, SteeringField))
}
func (s *hookSteerTestSession) pull(ctx context.Context) ([]PromptRequest, error) {
	s.mu.Lock()
	fn := s.puller
	s.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx)
}

func TestHookSteerAutoClaimsTextAndSkipsPictures(t *testing.T) {
	f := newRuntimeFixture(t)
	var sess *hookSteerTestSession
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		sess = &hookSteerTestSession{runtimeSession: s}
		return sess
	}
	first, err := f.submit(t, "first", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)

	// Two text follow-ups are accepted immediately without blocking and remain
	// queued until PreInvocation pulls them.
	r1, err := f.submit(t, "advice-1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := f.submit(t, "advice-2", "s2")
	if err != nil {
		t.Fatal(err)
	}
	// A picture follow-up is marked images_unsupported and stays queued.
	picture := []byte("synthetic picture")
	picID := strings.Repeat("42", 32)
	f.r.o.Attachments = runtimeAttachments{picID: picture}
	picSubmission := Submission{
		Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "s-pic", ContentHash: strings.Repeat("b", 64)},
		Message: pa.SendMessage{
			Fence:       f.fence(),
			Text:        "look at this",
			Attachments: []pa.Attachment{{ID: picID, MediaType: "image/png", Bytes: int64(len(picture))}},
		},
		Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		AuthorityCheck: func(context.Context) error { return nil },
	}
	rPic, err := f.r.Submit(t.Context(), picSubmission)
	if err != nil {
		t.Fatal(err)
	}
	picTurn := f.turn(t, rPic.ResourceID)
	if picTurn.State != pa.TurnQueued || picTurn.SteerFallback != pa.SteerFallbackImagesUnsupported {
		t.Fatalf("picture turn = state:%s fallback:%s, want queued/images_unsupported", picTurn.State, picTurn.SteerFallback)
	}

	// Simulate Antigravity PreInvocation hook callback.
	pulled, err := sess.pull(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(pulled) != 2 || pulled[0].Text != "advice-1" || pulled[1].Text != "advice-2" {
		t.Fatalf("pulled = %+v, want advice-1, advice-2", pulled)
	}
	for _, id := range []string{r1.ResourceID, r2.ResourceID} {
		turn := f.turn(t, id)
		if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID || turn.Steering {
			t.Fatalf("turn %s = state:%s joined:%q steering:%t", id, turn.State, turn.JoinedTurnID, turn.Steering)
		}
	}

	// Second PreInvocation hits the picture message at the head of the queue and skips it.
	pulled2, err := sess.pull(t.Context())
	if err != nil || len(pulled2) != 0 {
		t.Fatalf("second pull should skip picture turn, got %+v err=%v", pulled2, err)
	}

	// Finish first turn; picture turn now starts on its own turn.
	f.provider.session().reply <- PromptResult{FinalText: "done with advice"}
	nextPrompt := receivePrompt(t, f.provider)
	if nextPrompt.Turn.ID != rPic.ResourceID || len(nextPrompt.Images) != 1 {
		t.Fatalf("expected picture turn next, got turn=%s images=%d", nextPrompt.Turn.ID, len(nextPrompt.Images))
	}
	f.provider.session().reply <- PromptResult{FinalText: "saw picture"}
}

func TestHookSteerQueueModeOnlyClaimsExplicitSendNow(t *testing.T) {
	f := newRuntimeFixture(t)
	f.store.bot.ReplyInput = pa.ReplyInputQueue
	var sess *hookSteerTestSession
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		sess = &hookSteerTestSession{runtimeSession: s}
		return sess
	}

	first, err := f.submit(t, "first", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)

	queued, err := f.submit(t, "queued-only", "q1")
	if err != nil {
		t.Fatal(err)
	}
	// With ReplyInput=queue, PreInvocation must NOT pull automatically.
	pulled, err := sess.pull(t.Context())
	if err != nil || len(pulled) != 0 {
		t.Fatalf("queue mode should not auto-steer, got %+v err=%v", pulled, err)
	}

	// Explicit SendNow marks the turn for the next PreInvocation hook.
	if _, err := f.r.SendNow(t.Context(), SendNowRequest{
		Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "send-now-1", ContentHash: strings.Repeat("d", 64)},
		Fence:   f.fence(),
		TurnID:  queued.ResourceID,
	}); err != nil {
		t.Fatal(err)
	}
	pulled, err = sess.pull(t.Context())
	if err != nil || len(pulled) != 1 || pulled[0].Text != "queued-only" {
		t.Fatalf("explicit SendNow should be pulled on PreInvocation, got %+v err=%v", pulled, err)
	}
	turn := f.turn(t, queued.ResourceID)
	if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID {
		t.Fatalf("turn = state:%s joined:%q, want succeeded/%s", turn.State, turn.JoinedTurnID, first.ResourceID)
	}
	f.provider.session().reply <- PromptResult{FinalText: "done"}
}

func TestHookSteerSkipsPeerDecisionTurns(t *testing.T) {
	active := pa.Turn{ID: "running", State: pa.TurnRunning}
	peerDecision := pa.Turn{ID: "peer-d", State: pa.TurnQueued, Origin: pa.UserOrigin, DecisionExchangeID: "exchange-1"}
	ownDecision := pa.Turn{ID: "own-d", State: pa.TurnQueued, Origin: pa.UserOrigin}
	if hookSteerTurnEligible(peerDecision, active, false) || hookSteerTurnEligible(peerDecision, active, true) {
		t.Fatal("peer-exchange decision turn must never be hook-steered")
	}
	if !hookSteerTurnEligible(ownDecision, active, false) {
		t.Fatal("own-chat decision turn should be eligible for hook steering")
	}
}
