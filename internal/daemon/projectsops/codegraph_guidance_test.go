package projectsops

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/workflow"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestCodegraphGuidanceRefusedSendRestoresOnlyProvedUnsent(t *testing.T) {
	f, item := guidanceFixture(t)
	s := f.service
	ctx := context.Background()
	conversation := guidanceConversation(item)
	for _, tc := range []struct {
		name  string
		err   error
		state string
	}{
		{"pre-byte", app.Refusal{Code: "session_asking", Cause: terminal.Unsent{Why: "injected before typing"}}, "pending"},
		{"unsubmitted", app.Refusal{Code: "send_unsubmitted"}, "unknown"},
		{"partial", app.Refusal{Code: "send_failed"}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous, _, _ := sessionstore.New(s.runtime.Store.DB()).CodegraphGuidance(ctx, conversation)
			_, err := sessionstore.New(s.runtime.Store.DB()).ConfigureCodegraphGuidance(ctx, conversation, previous.Revision, true, true, "1", "en", false)
			if err != nil {
				t.Fatal(err)
			}
			suffix, finish, err := s.PrepareCodegraphSend(ctx, item.ID, item.ConversationID, "hello")
			if err != nil || suffix == "" {
				t.Fatal(suffix, err)
			}
			finish(tc.err)
			g, _, _ := sessionstore.New(s.runtime.Store.DB()).CodegraphGuidance(ctx, conversation)
			if g.State != tc.state {
				t.Fatal(g)
			}

		})
	}
}
func TestCodegraphGuidanceInfoUsesLaunchDefaultWithoutDuplicate(t *testing.T) {
	f, item := guidanceFixture(t)
	s := f.service
	ctx := context.Background()
	snap := sealedLaunchSnapshot(t, true)
	launch, err := s.runtime.Store.Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runtime.Store.Work.Workflow.RecordWorkflowTerminal(ctx, launch.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.runtime.Store.Work.Workflow.BindWorkflowConversation(ctx, launch.ID, item.ID, item.ConversationID); err != nil {
		t.Fatal(err)
	}
	var info contract.SessionInfo
	s.FillCodegraphGuidance(ctx, item, &info)
	if info.CodegraphGuidance == nil || info.CodegraphGuidance.State != "launch" {
		t.Fatal(info.CodegraphGuidance)
	}
	suffix, finish, err := s.PrepareCodegraphSend(ctx, item.ID, item.ConversationID, "hello")
	if err != nil || suffix != "" {
		t.Fatal("launch guide repeated", suffix, err)
	}
	finish(nil)
	_, _ = sessionstore.New(s.runtime.Store.DB()).ConfigureCodegraphGuidance(ctx, guidanceConversation(item), 1, false, false, "1", "en", false)
	suffix, finish, err = s.PrepareCodegraphSend(ctx, item.ID, item.ConversationID, "hello")
	if err != nil || !strings.Contains(suffix, "Stop using") {
		t.Fatal(suffix, err)
	}
	finish(nil)
}

// Keep the snapshot fixture within the public workflow contract.
func sealedLaunchSnapshot(t *testing.T, enabled bool) workflow.Snapshot {
	t.Helper()
	snap, err := workflow.Seal(workflow.Snapshot{Schema: 2, ProfileID: "clawdline", Version: "1", Source: "test", Instructions: "fixture", CodeGraphEnabled: enabled, Stages: []workflow.Stage{}})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestCodegraphGuidancePreferenceRejectsStaleMissingAndMalformedChoices(t *testing.T) {
	f, item := guidanceFixture(t)
	s := f.service
	for _, tc := range []struct {
		name, key, body string
		status          int
	}{
		{"no receipt", "", `{"conversation":"native-one","revision":0,"enabled":true,"again":false,"language":"en"}`, 400},
		{"other conversation", "other", `{"conversation":"native-old","revision":0,"enabled":true,"again":false,"language":"en"}`, 409},
		{"null choice", "null", `{"conversation":"native-one","revision":0,"enabled":null,"again":false,"language":"en"}`, 400},
		{"extra field", "extra", `{"conversation":"native-one","revision":0,"enabled":true,"again":false,"language":"en","path":"/tmp/other"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.request(http.MethodPost, guidancePath(item.ID), tc.body, tc.key, f.sender)
			if r.Code != tc.status {
				t.Fatal(r.Code, r.Body)
			}
		})
	}
	if _, found, _ := sessionstore.New(s.runtime.Store.DB()).CodegraphGuidance(context.Background(), guidanceConversation(item)); found {
		t.Fatal("invalid choice was saved")
	}
	w := f.request(http.MethodPost, guidancePath(item.ID), `{"conversation":"native-one","revision":0,"enabled":true,"again":false,"language":"en"}`, "read-only", f.reader)
	if w.Code != 403 {
		t.Fatal("read-only viewer changed preference", w.Code, w.Body)
	}
}

func TestCodegraphGuidanceCanDisableLaunchContextBeforeFirstHumanSend(t *testing.T) {
	f, item := guidanceFixture(t)
	s := f.service
	ctx := context.Background()
	snap := sealedLaunchSnapshot(t, true)
	launch, err := s.runtime.Store.Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runtime.Store.Work.Workflow.RecordWorkflowTerminal(ctx, launch.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.runtime.Store.Work.Workflow.BindWorkflowConversation(ctx, launch.ID, item.ID, item.ConversationID); err != nil {
		t.Fatal(err)
	}
	rec := f.request(http.MethodPost, guidancePath(item.ID), `{"conversation":"native-one","revision":0,"enabled":false,"again":false,"language":"en"}`, "initial-off", f.local)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	suffix, finish, err := s.PrepareCodegraphSend(ctx, item.ID, item.ConversationID, "hello")
	if err != nil || !strings.Contains(suffix, "Stop using") {
		t.Fatalf("launch opt-out was not provided: %q (%v)", suffix, err)
	}
	finish(nil)
	original, found, err := s.runtime.Store.Work.Workflow.WorkflowSnapshotForConversation(ctx, item.ConversationID)
	if err != nil || !found || !original.CodeGraphEnabled || original.Digest != snap.Digest {
		t.Fatal("immutable launch receipt was rewritten", original, err)
	}
}

func guidancePath(id string) string {
	return "/v1/sessions/" + url.PathEscape(id) + "/codegraph-guidance"
}

type guidanceSubroute struct {
	service *Service
	id      string
}

func (m guidanceSubroute) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{{
		Route:  httptransport.Route{Method: "*", Pattern: guidancePath(m.id)},
		Policy: httptransport.PolicyLocalOrSend("This device may read, and not send."),
		Handle: func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "fixture could not read the request")
				return
			}
			m.service.ConfigureCodegraphGuidance(r.Context(), w, r, m.id, body)
		},
	}}
}

func guidanceFixture(t *testing.T) (routerFixture, session.Session) {
	t.Helper()
	f := newProjectFixture(t, Options{})
	item := session.Session{ID: "%4", Assistant: session.AssistantCodex, ConversationID: "native-one", State: session.StateIdle}
	f.bindSessions(item)
	f.service.runtime.FillWorkflowInfo = func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
		snapshot, found, err := f.service.runtime.Store.Work.Workflow.WorkflowSnapshotForConversation(ctx, item.ConversationID)
		if err != nil {
			info.Workflow = &contract.SessionWorkflow{State: "unavailable"}
		} else if found {
			info.Workflow = &contract.SessionWorkflow{State: "recorded", CodegraphEnabled: &snapshot.CodeGraphEnabled}
		}
	}
	if _, err := nextconfig.Open(f.service.stateDir).Set(map[string]any{"codegraph_enabled": true}); err != nil {
		t.Fatal(err)
	}
	return newRouterFixture(t, f.service, guidanceSubroute{service: f.service, id: item.ID}), item
}
