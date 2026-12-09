package orchestrator

import (
	"context"
	"os"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botAgentFixture is a Bot whose agent runs a turn under botConversation,
// its dispatch the turn's own dispatch_work (here, DispatchAssistant under
// the turn's signed actor), and a work-completion sink that counts wakes.
func botAgentFixture(t *testing.T) (*Broker, context.Context, *botsvc.AssistantCurrent, *[]string, *[]botsvc.AssistantWorkSnapshot) {
	t.Helper()
	b, ctx, current, q, _ := assistantBrokerFixture(t)
	var completed []botsvc.AssistantWorkSnapshot
	testBridge(b).OnWorkCompleted = func(_ context.Context, s botsvc.AssistantWorkSnapshot) error {
		completed = append(completed, s)
		return nil
	}
	var asked []string
	testBotHost(b).OnBotAgent = func(_ context.Context, conversation string) (botsvc.BotCaller, bool) {
		if conversation != botConversation {
			return botsvc.BotCaller{}, false
		}
		return botsvc.BotCaller{Key: current.Fence.Key, Name: "Scout", Assistant: "codex", Directory: current.Project.Directory,
			Dispatch: func(ctx context.Context, id, title, brief string, claims []string, persona string) (pa.WorkLink, error) {
				asked = append(asked, id)
				if current.ActiveTurnID != q.TurnID {
					// What the host's turn fence answers once the turn is over.
					return pa.WorkLink{}, &pa.Failure{Code: pa.StaleGeneration, Field: "native_work_turn"}
				}
				w := q
				w.Command.IdempotencyKey, w.Title, w.Brief, w.Claims, w.Persona = id, title, brief, claims, persona
				out, err := b.DispatchAssistant(ctx, w)
				if err != nil {
					return pa.WorkLink{}, err
				}
				return AssistantWorkSnapshotOf(out.Record).Link, nil
			}}, true
	}
	return b, ctx, current, &asked, &completed
}

// botBrief writes the task.json `clawdline dispatch` writes and answers the
// request it posts.
func botBrief(t *testing.T, b *Broker, id, project, conversation string) dispatchsvc.DispatchRequest {
	t.Helper()
	writeBrief(t, b, id, project, map[string]any{
		"assistant": "codex", "title": "Change a.go", "instructions": "Change only a.go.", "claims": []string{"a.go"},
		"root": map[string]any{"session_id": conversation, "assistant": "codex"},
	})
	inv, err := b.Maintenance.ReadInventory(context.Background(), project, nil)
	if err != nil {
		t.Fatal(err)
	}
	return dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Generation: inv.Generation, Offered: true}
}

// `clawdline dispatch` from a Bot's agent answered root_unresolved and
// pointed at dispatch_work. It now is that dispatch_work: the task is the
// Bot's, and its end wakes the Bot's chat, not a terminal.
func TestABotAgentDispatchesFromTheCLIAsItsOwnDispatchWork(t *testing.T) {
	b, ctx, current, asked, completed := botAgentFixture(t)
	id := dispatchsvc.NewUUID()
	out, err := b.Dispatch.Dispatch(ctx, botBrief(t, b, id, current.Project.Directory, botConversation))
	if err != nil {
		t.Fatal(err)
	}
	r := out.Record
	if len(*asked) != 1 || (*asked)[0] != id {
		t.Fatalf("the Bot's dispatch was asked %v", *asked)
	}
	if r.AssistantOwner == nil || r.AssistantOwner.Fence != current.Fence || r.AssistantOwner.TurnID != current.ActiveTurnID ||
		r.Root != nil || r.RootTerminalID != "" || r.Title != "Change a.go" || len(r.Claims) != 1 || r.Claims[0] != "a.go" {
		t.Fatalf("not the Bot's task: %+v owner %+v", r, r.AssistantOwner)
	}
	if _, err := os.Stat(b.Ledger.Resources.Tasks.Path(id)); !os.IsNotExist(err) {
		t.Fatalf("the CLI's unused draft stayed: %v", err)
	}
	if _, err = b.Dispatch.Settle(ctx, r.ID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "done"}); err != nil {
		t.Fatal(err)
	}
	if len(*completed) != 1 || (*completed)[0].Link.TaskID != r.ID {
		t.Fatalf("the Bot was not woken: %+v", *completed)
	}
	// A retry of the same CLI task id is the same Bot command: one task.
	again, err := b.Dispatch.Dispatch(ctx, botBrief(t, b, id, current.Project.Directory, botConversation))
	if err != nil || again.Record.ID != r.ID {
		t.Fatalf("retry made %+v %v", again.Record.ID, err)
	}
}

func TestABotAgentWhoseTurnEndedOrAnUnknownConversationCannotDispatch(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	id := dispatchsvc.NewUUID()
	if _, err := b.Dispatch.Dispatch(ctx, botBrief(t, b, id, current.Project.Directory, "20000000-0000-4000-8000-000000000099")); refusalCode(err) != "root_unresolved" {
		t.Fatalf("unknown conversation answered %v", err)
	}
	current.ActiveTurnID = "a later turn"
	id = dispatchsvc.NewUUID()
	if _, err := b.Dispatch.Dispatch(ctx, botBrief(t, b, id, current.Project.Directory, botConversation)); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("ended turn answered %v", err)
	}
	rows, _, _ := b.Ledger.Records(ctx)
	if len(rows) != 0 {
		t.Fatalf("a refusal made %d task(s)", len(rows))
	}
}
