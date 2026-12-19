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

func TestHookSteerAllowsManualResumeAndGuardsBoundaries(t *testing.T) {
	t.Run("real manual resume allows auto and queue-mode hook steer", func(t *testing.T) {
		for _, mode := range []pa.ReplyInput{pa.ReplyInputSteer, pa.ReplyInputQueue} {
			t.Run(string(mode), func(t *testing.T) {
				f := newRuntimeFixture(t)
				f.store.mu.Lock()
				f.store.bot.ReplyInput = mode
				f.store.mu.Unlock()
				var sess *hookSteerTestSession
				f.provider.wrap = func(s *runtimeSession) ProviderSession {
					sess = &hookSteerTestSession{runtimeSession: s}
					return sess
				}
				orig, err := f.submit(t, "orig", "orig-1")
				if err != nil {
					t.Fatal(err)
				}
				receivePrompt(t, f.provider)
				closeWithLegacyRestart(t, f, orig.ResourceID, RestartConfirmedField)

				restarted, err := NewRuntime(f.r.o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = restarted.Close(context.Background()) })
				cmd := runtimeCommand(f.key, pa.SendOperation, pa.RestartContinuationPrefix+orig.ResourceID, orig.ResourceID)
				if _, err := restarted.Submit(t.Context(), Submission{
					Command: cmd, Message: pa.SendMessage{Fence: f.fence(), Text: resumePrompt},
					Feature: pa.FeatureState{Enabled: true}, Source: f.source, Notice: true,
					RestartSource: orig.ResourceID, AuthorityCheck: func(context.Context) error { return nil },
				}); err != nil {
					t.Fatal(err)
				}
				manual := receivePrompt(t, f.provider)

				second, err := restarted.Submit(t.Context(), personFollowUp(f, "s1", "follow-up text"))
				if err != nil {
					t.Fatal(err)
				}
				if mode == pa.ReplyInputQueue {
					if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 0 {
						t.Fatalf("queue mode should not auto-pull, got %+v err=%v", pulled, err)
					}
					if _, err := restarted.SendNow(t.Context(), SendNowRequest{
						Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "hook-now-1", ContentHash: strings.Repeat("d", 64)},
						Fence:   f.fence(),
						TurnID:  second.ResourceID,
					}); err != nil {
						t.Fatal(err)
					}
				}
				pulled, err := sess.pull(t.Context())
				if err != nil || len(pulled) != 1 || pulled[0].Text != "follow-up text" {
					t.Fatalf("pulled = %+v err=%v, want follow-up text", pulled, err)
				}
				turn := f.turn(t, second.ResourceID)
				if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != manual.Turn.ID {
					t.Fatalf("steered turn = state:%s joined:%q, want succeeded/%s", turn.State, turn.JoinedTurnID, manual.Turn.ID)
				}
				f.provider.session().reply <- PromptResult{FinalText: "done"}
			})
		}
	})

	t.Run("real automatic read-only restart blocks hook steer", func(t *testing.T) {
		f := newRuntimeFixture(t)
		var sess *hookSteerTestSession
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			sess = &hookSteerTestSession{runtimeSession: s}
			return sess
		}
		orig, err := f.submit(t, "orig", "orig-ro")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		closeWithLegacyRestart(t, f, orig.ResourceID, RestartConfirmedField)

		restarted, err := NewRuntime(f.r.o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = restarted.Close(context.Background()) })
		if err := restarted.ResumeInterrupted(t.Context(), f.key); err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		second, err := restarted.Submit(t.Context(), personFollowUp(f, "s-ro", "blocked text"))
		if err != nil {
			t.Fatal(err)
		}
		if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 0 {
			t.Fatalf("read-only restart pulled %+v err=%v, want 0", pulled, err)
		}
		if turn := f.turn(t, second.ResourceID); turn.State != pa.TurnQueued {
			t.Fatalf("turn state = %s, want queued", turn.State)
		}
		f.provider.session().reply <- PromptResult{FinalText: "done"}
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "done2"}
	})

	t.Run("hook steer never claims secret handoff replies or queued network turns", func(t *testing.T) {
		f := newRuntimeFixture(t)
		var sess *hookSteerTestSession
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			sess = &hookSteerTestSession{runtimeSession: s}
			return sess
		}
		if _, err := f.submit(t, "first", "first"); err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)

		secSub := personFollowUp(f, "secret-hook", "Claim secret")
		secSub.Decision = &pa.PermissionOffer{
			ID:            "secret-hook-offer",
			Fence:         f.fence(),
			State:         pa.PermissionResolved,
			Kind:          pa.SecretHandoffOfferKind,
			SecretHandoff: &pa.SecretHandoffRequest{Label: "Token", Reason: "Test", Status: pa.SecretHandoffStatusReceived},
		}
		secRec, err := f.r.Submit(t.Context(), secSub)
		if err != nil {
			t.Fatal(err)
		}
		// Even after manual SendNow, hook pull must never claim a secret handoff reply.
		if _, err := f.r.SendNow(t.Context(), SendNowRequest{
			Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "hook-now-sec", ContentHash: strings.Repeat("e", 64)},
			Fence:   f.fence(),
			TurnID:  secRec.ResourceID,
		}); err != nil {
			t.Fatal(err)
		}
		if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 0 {
			t.Fatalf("hook pull claimed secret handoff reply: %+v err=%v", pulled, err)
		}

		// A queued network turn must also never be eligible for hook steering.
		active := pa.Turn{ID: "running", State: pa.TurnRunning}
		netQueued := pa.Turn{ID: "net-q", State: pa.TurnQueued, Origin: pa.NetworkRequestOrigin, Network: &pa.NetworkWork{}}
		if hookSteerTurnEligible(netQueued, active, false) || hookSteerTurnEligible(netQueued, active, true) {
			t.Fatal("queued network turn must never be eligible for hook steering")
		}
		f.provider.session().reply <- PromptResult{FinalText: "done1"}
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "done2"}
	})
}

func TestQuotingSteeredFollowUpAfterForgetRespectsJoinedTurnRevision(t *testing.T) {
	f := newRuntimeFixture(t)
	var sess *hookSteerTestSession
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		sess = &hookSteerTestSession{runtimeSession: s}
		return sess
	}

	// Turn 1 runs before a forget fence; a follow-up steered into it must be
	// refused when quoted after the forget fence advances past revision 1.
	first, err := f.submit(t, "pre-host", "pre-host")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	preSteer, err := f.r.Submit(t.Context(), personFollowUp(f, "pre-steer", "pre-forget steered message"))
	if err != nil {
		t.Fatal(err)
	}
	if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 1 {
		t.Fatalf("pre-forget pull = %+v err=%v", pulled, err)
	}
	preSteerTurn := f.turn(t, preSteer.ResourceID)
	if preSteerTurn.State != pa.TurnSucceeded || preSteerTurn.JoinedTurnID != first.ResourceID || preSteerTurn.MemoryRevision != 0 {
		t.Fatalf("pre-forget steered turn = %+v", preSteerTurn)
	}
	f.provider.session().reply <- PromptResult{FinalText: "pre-done"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)

	// Advance the forget fence to revision 2 (current memory revision becomes 3).
	f.memory.mu.Lock()
	f.memory.current.Revision = 3
	f.memory.current.ForgottenThrough = 2
	f.memory.snapshot = pa.ContextSnapshot{Memory: f.memory.current, ProvenanceComplete: true}
	f.memory.mu.Unlock()

	// Turn 2 starts after the forget fence (MemoryRevision == 3); a follow-up
	// steered into it keeps MemoryRevision == 0 on its own row, joined to Turn 2.
	second, err := f.submit(t, "post-host", "post-host")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	postSteer, err := f.r.Submit(t.Context(), personFollowUp(f, "post-steer", "post-forget steered message"))
	if err != nil {
		t.Fatal(err)
	}
	if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 1 {
		t.Fatalf("post-forget pull = %+v err=%v", pulled, err)
	}
	postSteerTurn := f.turn(t, postSteer.ResourceID)
	if postSteerTurn.State != pa.TurnSucceeded || postSteerTurn.JoinedTurnID != second.ResourceID || postSteerTurn.MemoryRevision != 0 {
		t.Fatalf("post-forget steered turn = %+v", postSteerTurn)
	}
	f.provider.session().reply <- PromptResult{FinalText: "post-done"}
	awaitTurn(t, f, second.ResourceID, pa.TurnSucceeded)

	// Quoting the pre-forget steered message must still fail closed.
	if _, err := f.submitQuote(t, "quote-pre", "follow up on old", preSteerTurn.MessageID); pa.Code(err) != pa.ContextStale {
		t.Fatalf("quoting pre-forget steered message = %v, want pa_context_stale", err)
	}

	// Quoting the post-forget steered message must succeed and deliver the quote.
	quoted, err := f.submitQuote(t, "quote-post", "follow up on new", postSteerTurn.MessageID)
	if err != nil {
		t.Fatalf("quoting post-forget steered message failed: %v", err)
	}
	req := receivePrompt(t, f.provider)
	if req.Quote == nil || req.Quote.MessageID != postSteerTurn.MessageID || req.Quote.Text != "post-forget steered message" {
		t.Fatalf("prompt quote = %+v, want post-forget steered message", req.Quote)
	}
	f.provider.session().reply <- PromptResult{FinalText: "quoted-done"}
	waitTurnRec := quoted.ResourceID
	awaitTurn(t, f, waitTurnRec, pa.TurnSucceeded)
}

func TestRestartedHostTurnNeverPromotesPreForgetSteerAcrossForget(t *testing.T) {
	t.Run("restart_across_forget_refuses_pre_forget_steer", func(t *testing.T) {
		f := newRuntimeFixture(t)
		var sess *hookSteerTestSession
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			sess = &hookSteerTestSession{runtimeSession: s}
			return sess
		}
		host, err := f.submit(t, "host", "initial request")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		steered, err := f.r.Submit(t.Context(), personFollowUp(f, "steer-1", "pre-forget steered input"))
		if err != nil {
			t.Fatal(err)
		}
		if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 1 {
			t.Fatalf("pull = %+v err=%v", pulled, err)
		}
		steeredTurn := f.turn(t, steered.ResourceID)

		// Restart the daemon, advance the forget boundary past revision 1, and
		// recover the host turn at revision 2 on the same Turn ID.
		restarted := restartEngine(t, f.r, f.key, func() {
			f.memory.mu.Lock()
			f.memory.current.Revision = 2
			f.memory.current.ForgottenThrough = 2
			f.memory.snapshot = pa.ContextSnapshot{Memory: f.memory.current, ProvenanceComplete: true}
			f.memory.mu.Unlock()
		})
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "recovered"}
		awaitTurn(t, f, host.ResourceID, pa.TurnSucceeded)

		hostTurn := f.turn(t, host.ResourceID)
		if hostTurn.RestartAttempts != 1 || hostTurn.MemoryRevision != 2 {
			t.Fatalf("host turn after recovery = %+v, want RestartAttempts=1 MemoryRevision=2", hostTurn)
		}
		if _, err := restarted.Submit(t.Context(), Submission{
			Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "quote-after-restart", ContentHash: strings.Repeat("a", 64)},
			Message: pa.SendMessage{Fence: f.fence(), Text: "quoting old steer", QuoteMessageID: steeredTurn.MessageID},
			Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		}); pa.Code(err) != pa.ContextStale {
			t.Fatalf("quoting pre-forget steer after restart = %v, want pa_context_stale", err)
		}
		x, err := f.store.Export(t.Context(), f.key)
		if err != nil {
			t.Fatal(err)
		}
		probeTurn := pa.Turn{ID: "probe", Fence: f.fence(), MessageID: "probe-msg", State: pa.TurnRunning, MemoryRevision: 2, Instructions: x.Bot.Instructions}
		x.Messages = append(x.Messages, pa.Message{ID: probeTurn.MessageID, TurnID: probeTurn.ID, Fence: probeTurn.Fence, Seq: int64(len(x.Messages) + 1), Kind: pa.UserMessage, Text: "next"})
		h, err := newSessionHandoff(x, probeTurn, f.memory.snapshot)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range h.Continuation {
			if q.MessageID == steeredTurn.MessageID {
				t.Fatalf("pre-forget steer leaked into fresh handoff after host restart: %+v", h.Continuation)
			}
		}
	})

	t.Run("restart_without_crossing_forget_keeps_post_forget_steer", func(t *testing.T) {
		f := newRuntimeFixture(t)
		f.memory.mu.Lock()
		f.memory.current.Revision = 3
		f.memory.current.ForgottenThrough = 2
		f.memory.snapshot = pa.ContextSnapshot{Memory: f.memory.current, ProvenanceComplete: true}
		f.memory.mu.Unlock()
		var sess *hookSteerTestSession
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			sess = &hookSteerTestSession{runtimeSession: s}
			return sess
		}
		host, err := f.submit(t, "host-post", "post-forget request")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		steered, err := f.r.Submit(t.Context(), personFollowUp(f, "steer-post", "post-forget steered input"))
		if err != nil {
			t.Fatal(err)
		}
		if pulled, err := sess.pull(t.Context()); err != nil || len(pulled) != 1 {
			t.Fatalf("pull = %+v err=%v", pulled, err)
		}
		steeredTurn := f.turn(t, steered.ResourceID)

		restarted := restartEngine(t, f.r, f.key, nil)
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "recovered"}
		awaitTurn(t, f, host.ResourceID, pa.TurnSucceeded)

		quoted, err := restarted.Submit(t.Context(), Submission{
			Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "quote-post-restart", ContentHash: strings.Repeat("b", 64)},
			Message: pa.SendMessage{Fence: f.fence(), Text: "quoting post-forget steer", QuoteMessageID: steeredTurn.MessageID},
			Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		})
		if err != nil {
			t.Fatalf("quoting post-forget steer after restart failed: %v", err)
		}
		req := receivePrompt(t, f.provider)
		if req.Quote == nil || req.Quote.MessageID != steeredTurn.MessageID {
			t.Fatalf("prompt quote = %+v, want %s", req.Quote, steeredTurn.MessageID)
		}
		f.provider.session().reply <- PromptResult{FinalText: "done"}
		awaitTurn(t, f, quoted.ResourceID, pa.TurnSucceeded)
	})
}
