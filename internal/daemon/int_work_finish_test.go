package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestTheFinishRouteClosesALandedItemWithOnlyTheNotes(t *testing.T) {
	s, p, v := intWorkAssignmentServer(t, session.StateWorking)
	owned, err := s.intWorkAssign(context.Background(), v.Item.ID, "local", v.Item.Version,
		"existing_session", p.s.ID, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	owned, err = workV2(s.Server).Advance(context.Background(), v.Item.ID, app.AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
		SessionID: p.s.ConversationID, Next: work.PhaseImplementing, Actor: p.s.ConversationID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	record, _ := json.Marshal(orchestrator.Record{
		ID:              "7a5c0000-0000-4000-8000-0000000000e1",
		Kind:            "custom",
		Title:           "the child",
		WorkID:          v.Item.ID,
		State:           orchestrator.StateSuccess,
		CreatedAt:       at,
		FinishedAt:      at,
		Root:            &orchestrator.RootRef{SessionID: p.s.ConversationID, Assistant: "codex"},
		Landing:         &orchestrator.Landing{State: orchestrator.LandingLanded, Target: "main", Commit: strings.Repeat("d", 40), At: at},
		RecordOwnership: brokerstate.RecordOwnership{WorkFrom: work.WorkNamed},
	})
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: "7a5c0000-0000-4000-8000-0000000000e1",
		Project: v.Item.ProjectPath, Assistant: "codex", State: "success", CreatedAt: at, SecretHash: "h", Record: record}, nil); err != nil {
		t.Fatal(err)
	}
	finish := func(key string, fields map[string]any) *httptest.ResponseRecorder {
		fields["expected_version"], fields["session_id"] = owned.Item.Version, p.s.ConversationID
		body, _ := json.Marshal(fields)
		req := httptest.NewRequest(http.MethodPost, "/v1/work/v2/agent/items/"+v.Item.ID+"/finish", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		s.intWorkAuthorizeMachine(req)
		rec := httptest.NewRecorder()
		s.intWorkServe(rec, req)
		return rec
	}
	rec := finish("finish-without-verification", map[string]any{"deployment": "rebuilt"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "verification_required") {
		t.Fatalf("without verification: %d %s", rec.Code, rec.Body)
	}
	rec = finish("finish-once", map[string]any{"verification": "go test ./... passed", "deployment": "rebuilt"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"phase":"done"`) {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body)
	}
	done, err := workV2(s.Server).Item(context.Background(), v.Item.ID)
	if err != nil || done.Item.Phase != work.PhaseDone {
		t.Fatalf("stored: %+v %v", done.Item, err)
	}
	rec = finish("finish-again", map[string]any{"verification": "again", "deployment": "again"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"phase":"done"`) {
		t.Fatalf("finish again: %d %s", rec.Code, rec.Body)
	}
	again, err := workV2(s.Server).Item(context.Background(), v.Item.ID)
	if err != nil || again.Item.Version != done.Item.Version {
		t.Fatalf("the second finish wrote: %d -> %d %v", done.Item.Version, again.Item.Version, err)
	}
}
