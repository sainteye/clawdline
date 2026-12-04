package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestBoardCardsSurfaceStaleImplementingItemsStepCountsAndUnassign(t *testing.T) {
	ctx := context.Background()
	s, pane, v := workV2AssignmentServer(t, session.StateIdle)
	base := time.Date(2026, 11, 3, 22, 30, 0, 0, time.UTC)
	clock := base
	s.workV2().Now = func() time.Time { return clock }

	owned, err := s.assignWorkV2(ctx, v.Item.ID, "local", v.Item.Version,
		"existing_session", pane.s.ID, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	impl, err := s.workV2().Advance(ctx, v.Item.ID, app.AdvanceWorkV2{
		ExpectedVersion: owned.Item.Version, Next: work.PhaseImplementing,
		SessionID: pane.s.ConversationID,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	step1, err := s.workV2().AddStep(ctx, v.Item.ID, app.AddStepV2{
		ExpectedVersion: impl.Item.Version, SessionID: pane.s.ConversationID, Title: "First step", Position: 0,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	step2, err := s.workV2().AddStep(ctx, v.Item.ID, app.AddStepV2{
		ExpectedVersion: step1.Item.Version, SessionID: pane.s.ConversationID, Title: "Second step", Position: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := s.workV2().CompleteStep(ctx, v.Item.ID, step1.Steps[0].ID, pane.s.ConversationID, step2.Item.Version, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Advance clock by 31 days with no further updates.
	clock = base.Add(31 * 24 * time.Hour)

	readCard := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		s.workV2Route(rec, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items?status=open&view=cards-v1", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("read cards: %d %s", rec.Code, rec.Body)
		}
		var page struct {
			Rows []map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) != 1 {
			t.Fatalf("got %d cards, want 1", len(page.Rows))
		}
		return page.Rows[0]
	}

	// 1. Live idle owner + 31 days silent -> stale with stale_days and step_counts.
	card := readCard()
	if card["condition"] != string(work.ConditionStale) {
		t.Fatalf("condition = %v, want %q", card["condition"], work.ConditionStale)
	}
	if days, _ := card["stale_days"].(float64); days != 31 {
		t.Fatalf("stale_days = %v, want 31", card["stale_days"])
	}
	sc, ok := card["step_counts"].(map[string]any)
	if !ok || sc["total"] != float64(2) || sc["done"] != float64(1) || sc["open"] != float64(1) {
		t.Fatalf("step_counts = %#v, want total=2 done=1 open=1", card["step_counts"])
	}

	// 2. Actively working owner does not false-alarm as stale.
	pane.s.State = session.StateWorking
	card = readCard()
	if card["condition"] != nil {
		t.Fatalf("actively working owner got condition = %v, want nil", card["condition"])
	}
	if _, exists := card["stale_days"]; exists {
		t.Fatalf("actively working owner got stale_days = %v, want absent", card["stale_days"])
	}

	// 3. Unassign returns the item cleanly to unassigned (phase=created, condition=nil).
	rec := httptest.NewRecorder()
	body := fmt.Sprintf(`{"expected_version":%d}`, completed.Item.Version)
	req := personWorkV2Request(http.MethodPost, "/v1/work/v2/items/"+v.Item.ID+"/unassign",
		body, "unassign-stale-1")
	s.workV2Route(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unassign: %d %s", rec.Code, rec.Body)
	}
	var unassigned struct {
		Item workV2ItemWire `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &unassigned); err != nil {
		t.Fatal(err)
	}
	if unassigned.Item.Phase != string(work.PhaseCreated) || unassigned.Item.Area != "unassigned" ||
		unassigned.Item.OwnerSession != nil || unassigned.Item.Condition != nil {
		t.Fatalf("unassign left phase=%q area=%q owner=%v cond=%v",
			unassigned.Item.Phase, unassigned.Item.Area, unassigned.Item.OwnerSession, unassigned.Item.Condition)
	}
}
