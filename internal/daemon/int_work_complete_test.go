package daemon

import ()

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestAPersonCompletesAnItemByHandOverTheRoute(t *testing.T) {
	s, p, v := intWorkAssignmentServer(t, session.StateWorking)
	owned, err := workV2(s.Server).Assign(context.Background(), v.Item.ID, app.AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: p.s.ConversationID, TerminalID: p.s.ID, Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/work/v2/items/" + v.Item.ID + "/complete"

	stale := httptest.NewRecorder()
	s.intWorkServe(stale, intWorkPersonRequest(http.MethodPost, path,
		fmt.Sprintf(`{"expected_version":%d}`, v.Item.Version), "complete-stale"))
	if stale.Code != http.StatusConflict || intWorkCodeOf(t, stale) != "version_conflict" {
		t.Fatalf("stale completion: %d %s", stale.Code, stale.Body)
	}

	body := fmt.Sprintf(`{"expected_version":%d,"note":"Done outside the Session."}`, owned.Item.Version)
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, intWorkPersonRequest(http.MethodPost, path, body, "complete-by-hand"))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	var answer struct {
		Item intWorkItemWire `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Item.Phase != "done" || answer.Item.OwnerSession != nil || answer.Item.ClosedAt == nil {
		t.Fatalf("completed item = %+v", answer.Item)
	}

	replay := httptest.NewRecorder()
	s.intWorkServe(replay, intWorkPersonRequest(http.MethodPost, path, body, "complete-by-hand"))
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotent-Replayed") != "true" ||
		replay.Body.String() != rec.Body.String() {
		t.Fatalf("replay: %d %s, headers=%v", replay.Code, replay.Body, replay.Header())
	}

	again := httptest.NewRecorder()
	s.intWorkServe(again, intWorkPersonRequest(http.MethodPost, path,
		fmt.Sprintf(`{"expected_version":%d}`, answer.Item.Version), "complete-twice"))
	if again.Code != http.StatusConflict || intWorkCodeOf(t, again) != "item_terminal" {
		t.Fatalf("second completion: %d %s", again.Code, again.Body)
	}

	current, err := workV2(s.Server).Item(context.Background(), v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed := 0
	for _, event := range current.Events {
		if event.Kind == "item.completed" {
			completed++
			if event.Actor != "device:"+s.intWorkPersonID {
				t.Fatalf("completion actor = %q", event.Actor)
			}
		}
	}
	if completed != 1 {
		t.Fatalf("completion events = %+v", current.Events)
	}
	if got := p.intWorkDone(); len(got) != 0 {
		t.Fatalf("a completion typed into the Session: %v", got)
	}
}
