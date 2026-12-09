package orchestrator

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A saved default the assistant's own list does not offer is refused at
// admission, naming what it offers, before a task, a checkout or a tab exists.
func TestADispatchWhoseModelIsNotOfferedIsRefusedBeforeAnythingOpens(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "b7000000-0000-4000-8000-000000000042"
	launcher := &hangUpLauncher{openingLauncher: openingLauncher{pane: "%42"}, hangUp: func() {}}
	b.Host.Launcher = launcher
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation}}
	}
	b.testSettings().OnDefaultModel = func(string) string { return "synthetic-gone-high" }
	asked := ""
	b.Dispatch.ModelOffered = func(assistant, model string) (bool, []string) {
		asked = assistant + " " + model
		return false, []string{"synthetic-neon", "synthetic-argon"}
	}
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": string(session.AssistantClaude)})
	_, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	var r orchmodel.Refusal
	if !errors.As(err, &r) || r.Code != "model_not_offered" || r.Extra["model"] != "synthetic-gone-high" ||
		!slices.Equal(r.Extra["available"].([]string), []string{"synthetic-neon", "synthetic-argon"}) {
		t.Fatalf("refusal=%#v", err)
	}
	if asked != "claude synthetic-gone-high" {
		t.Fatalf("asked %q", asked)
	}
	if _, _, err := b.Ledger.Record(ctx, id); !isNotFound(err) || launcher.opened != 0 {
		t.Fatalf("a refused dispatch left a record (%v) or opened %d tabs", err, launcher.opened)
	}

	// An offered model, or no list to check against, admits the dispatch.
	b.Dispatch.ModelOffered = func(string, string) (bool, []string) { return true, nil }
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{
			{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
			{ID: launcher.pane, Assistant: session.AssistantClaude},
		}
	}
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil || out.Record.State != orchmodel.StateSpawning || launcher.opened != 1 {
		t.Fatalf("offered model: state=%v error=%v opened=%d", out.Record.State, err, launcher.opened)
	}
}
