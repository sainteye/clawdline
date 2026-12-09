package projectassistantstore

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type supplementFailureStore struct {
	*Store
	beforeAppend func()
	loseReply    bool
}

func (s *supplementFailureStore) AppendExchange(ctx context.Context, q app.ExchangeAdmission) (app.ExchangeSupplementAdmission, error) {
	if s.beforeAppend != nil {
		s.beforeAppend()
	}
	result, err := s.Store.AppendExchange(ctx, q)
	if err == nil && s.loseReply {
		s.loseReply = false
		return app.ExchangeSupplementAdmission{}, failure(pa.OutcomeUnknown, "fixture_lost_append_reply")
	}
	return result, err
}

func TestBotSupplementRacesCompletionAndReplaysLostAdmission(t *testing.T) {
	for _, mode := range []string{"finish before append commit", "append committed but response lost"} {
		t.Run(mode, func(t *testing.T) {
			_, store, _ := testDB(t)
			a, b := seed(t, store, "a"), seed(t, store, "b")
			useBackgroundPeerWorker(t, store, b.Key)
			repo := &supplementFailureStore{Store: store}
			provider := &recoveryPeer{sent: make(chan app.PromptRequest, 1), result: make(chan app.PromptResult, 1)}
			var ids atomic.Int64
			r, err := app.NewRuntime(app.RuntimeOptions{Repository: repo, Memory: store, WorkBridge: provider, ProjectResolver: recoveryResolver{a.Project}, Provider: provider,
				Clock: time.Now, ID: func() string { return fmt.Sprintf("supplement-%d", ids.Add(1)) }, Authorize: func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
					return pa.FeatureState{Enabled: true}, recoverySource(a.Key), nil
				}, Limits: app.RuntimeLimits{MaxBots: 2, PromptTimeout: 3 * time.Second, CleanupTimeout: time.Second}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := r.Close(testContext); err != nil {
					t.Error(err)
				}
			})
			if _, err = r.Submit(t.Context(), recoverySubmission(t, store, a, "source-input")); err != nil {
				t.Fatal(err)
			}
			var source pa.Turn
			select {
			case prompt := <-provider.sent:
				source = prompt.Turn
			case <-t.Context().Done():
				t.Fatal("source prompt did not start")
			case <-time.After(3 * time.Second):
				t.Fatal("source prompt did not start")
			}
			original, err := r.Collaboration.MessageBot(t.Context(), source.Fence, source.ID, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Initial request.", IdempotencyKey: "original"})
			if err != nil || original.MessageDelivery != pa.BotMessageNewExchange {
				t.Fatalf("initial request = %+v, %v", original, err)
			}
			worker, err := store.StartBackgroundTask(t.Context(), b.Key, time.Now())
			if err != nil || worker != original.Recipient().Key {
				t.Fatalf("start worker = %v, %v", worker, err)
			}
			active := reviewStart(t, store, worker, original.RequestTurnID)
			want, turns, exchanges := pa.BotMessageQueuedInThread, 2, 1
			if mode == "finish before append commit" {
				want, turns, exchanges = pa.BotMessageNewExchange, 1, 2
				repo.beforeAppend = func() {
					repo.beforeAppend = nil
					m := reviewFinish(t, store, worker, active, pa.TurnSucceeded)
					if _, err = store.FinishExchange(t.Context(), m, "Original reply."); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				repo.loseReply = true
			}
			q := pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Add one condition.", IdempotencyKey: "supplement", ReplyToExchangeID: original.ID}
			got, err := r.Collaboration.MessageBot(t.Context(), source.Fence, source.ID, q)
			if mode == "append committed but response lost" {
				if pa.Code(err) != pa.OutcomeUnknown {
					t.Fatalf("the first call did not lose its response: %+v, %v", got, err)
				}
				got, err = r.Collaboration.MessageBot(t.Context(), source.Fence, source.ID, q)
			}
			if err != nil || got.MessageDelivery != want || (got.ID == original.ID) != (want == pa.BotMessageQueuedInThread) {
				t.Fatalf("delivery = %+v, %v, want %s", got, err, want)
			}
			again, err := r.Collaboration.MessageBot(t.Context(), source.Fence, source.ID, q)
			if err != nil || again.ID != got.ID || again.MessageDelivery != want || again.SupplementTurnID != got.SupplementTurnID {
				t.Fatalf("replayed delivery = %+v, %v", again, err)
			}
			x, err := store.Export(t.Context(), worker)
			if err != nil || len(x.Turns) != turns {
				t.Fatalf("original worker turns = %+v, %v", x.Turns, err)
			}
			x, err = store.Export(t.Context(), a.Key)
			if err != nil || len(x.Exchanges) != exchanges {
				t.Fatalf("source exchanges = %+v, %v", x.Exchanges, err)
			}
		})
	}
}
