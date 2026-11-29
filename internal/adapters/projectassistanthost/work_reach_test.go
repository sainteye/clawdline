package projectassistanthost

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A turn that may not start work, as in a personal workspace or after the
// dispatch policy is turned off, still reads the work its Bot dispatched.
// Starting new work stays refused.
func TestNativeWorkReadsWithoutDispatchAbility(t *testing.T) {
	var off atomic.Bool
	n := startNative(t, func(f *hostFixture) {
		policy := f.o.DispatchPolicy
		f.o.DispatchPolicy = func(ctx context.Context, key pa.BotKey) (DispatchPolicy, error) {
			p, err := policy(ctx, key)
			if off.Load() {
				p.Allowed = false
			}
			return p, err
		}
	})
	ctx := context.Background()
	link := dispatchUnrequested(t, n, "work")
	off.Store(true)
	if _, err := n.f.send(t, n.bot, "two"); err != nil {
		t.Fatal(err)
	}
	session := fixtureReceive(t, n.f.p.sessions)
	tools := fixtureReceive(t, n.openedTools)
	fixtureReceive(t, n.f.p.sent)
	if !tools.ToolVisible("work_status") || !tools.ToolVisible("message_work") || tools.ToolVisible("dispatch_work") {
		t.Fatal("work tools follow dispatch ability instead of the dispatched work")
	}
	if read, err := tools.Status(ctx, link.TaskID); err != nil || read.TaskID != link.TaskID {
		t.Fatalf("work_status without dispatch ability: %+v %v", read, err)
	}
	var refused *pa.Failure
	if _, err := tools.Dispatch(ctx, "more", "More work", "Change only a.go.", []string{"a.go"}); !errors.As(err, &refused) || refused.Field != "dispatch_policy" {
		t.Fatalf("new work without dispatch ability: %v", err)
	}
	session.reply <- app.PromptResult{FinalText: "Read it."}
}
