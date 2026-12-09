package workv2

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestALeftoverProposalFromTheRootEndsTheResend(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	b := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	})
	s := New(dir)
	s.BindRuntime(Runtime{Store: st, Broker: daemonports.NewWorkBroker(b)})
	fixture := newWorkFixture(t, dir, s)
	ctx := context.Background()

	settled := func(id string) brokerstate.Record {
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Kind: "custom", Assistant: "claude",
			Title: "child", ProjectDir: "/p", State: model.StateBriefed, CreatedAt: time.Now(),
			Root: &model.RootRef{SessionID: "root-conv", Assistant: "claude"}}
		body, _ := json.Marshal(r)
		if _, err := st.Tasks.Broker.CreateBrokerTask(ctx, ledger.BrokerRow{ID: id, Project: "/p", Assistant: "claude",
			State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: brokerstate.HashSecret("s"),
			Record: body}, nil); err != nil {
			t.Fatal(err)
		}
		out, err := b.Dispatch.Settle(ctx, id, model.StateSuccess, "done", &taskdir.Result{
			Status: "success", Summary: "done",
			Leftovers: []work.Leftover{{Title: "the retry ladder has no ceiling", Why: "out of budget"}}})
		if err != nil {
			t.Fatal(err)
		}
		if out.Notice == nil {
			t.Fatal("a finished task with no completion envelope")
		}
		return out
	}
	propose := func(key, session, id string, machine, needsUser bool) *httptest.ResponseRecorder {
		body := `{"session_id":"` + session + `","task_id":"` + id + `","leftover":"the retry ladder has no ceiling"}`
		if needsUser {
			body = `{"session_id":"` + session + `","task_id":"` + id +
				`","leftover":"the retry ladder has no ceiling","needs_user":{"kind":"device",` +
				`"action":"run the relay once on your phone","unblocks":"the root can finish the real-device verification"}}`
		}
		path := "/v1/orchestrator/proposals"
		if machine {
			return fixture.serve(fixture.agent(http.MethodPost, path, body, key))
		}
		req := newRequest(http.MethodPost, path, body, key)
		req.Header.Set("X-Clawdline-Task-Secret", "s")
		return fixture.serve(req)
	}
	state := func(id string) model.NoticeState {
		after, _, err := b.Ledger.Record(ctx, id)
		if err != nil || after.Notice == nil {
			t.Fatalf("reading the notice back: %v", err)
		}
		return after.Notice.State
	}

	mine := settled("7a5c0000-0000-4000-8000-000000000011")
	if rec := propose("q1", "root-conv", mine.ID, true, false); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"state":"answered"`) ||
		!strings.Contains(rec.Body.String(), `"answer":"later"`) ||
		!strings.Contains(rec.Body.String(), `"item":`) {
		t.Fatalf("the root's own proposal: %d %s", rec.Code, rec.Body)
	}
	if got := state(mine.ID); got != model.NoticeAcknowledged {
		t.Fatalf("the root proposed its child's leftover and the notice is %q", got)
	}

	// The child's own proposal about its own leftover arrives on the same route,
	// with the task secret, and is recorded as its root's line of work — but the
	// root has still been told nothing, so the notice stands.
	childs := settled("7a5c0000-0000-4000-8000-000000000012")
	if rec := propose("q2", "", childs.ID, false, false); rec.Code != 201 {
		t.Fatalf("the child's own proposal: %d %s", rec.Code, rec.Body)
	}
	if got := state(childs.ID); got == model.NoticeAcknowledged {
		t.Fatal("a child's proposal closed the notice its root had not read")
	}

	// The wire can ask only by carrying the structured dependency. The
	// recorded sentence is the real action and what it unblocks, not whether
	// the work should be registered.
	blocked := settled("7a5c0000-0000-4000-8000-000000000013")
	if rec := propose("q3", "root-conv", blocked.ID, true, true); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"state":"pending"`) ||
		!strings.Contains(rec.Body.String(), "run the relay once on your phone") ||
		!strings.Contains(rec.Body.String(), "the root can finish the real-device verification") ||
		strings.Contains(rec.Body.String(), "要不要登記") {
		t.Fatalf("the blocked proposal: %d %s", rec.Code, rec.Body)
	}
}
