package orchestratorhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
)

func workflowRequest(h http.Handler, body, credential string, machine bool, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757/v1/orchestrator/sessions/%2542/workflow", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if machine {
		req.Header.Set("X-Clawdline-Orchestrator", credential)
	} else {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The helper's begin and deliver are answered, not refused, and nothing is
// recorded for them — and the answer cannot be read as the Swift app's
// receipt, which was a 202 with `workflow_<operation>_recorded` and an item.
// Before W8 this path was "404 that is not a session action", which the
// helper prints as a broken step in every session still running it.
func TestTheRetiredWorkflowStepIsAnsweredAndRecordsNothing(t *testing.T) {
	b := moduleBroker(t)
	svc := New(Runtime{Store: b.Ledger.Store.Events.(*store.Store)})
	handler, local, machine := moduleRouter(t, b.Ledger.Dir, svc)
	writesBefore := b.Ledger.Store.Events.(*store.Store).Stats().Writes
	key := map[string]string{"Idempotency-Key": "k-1", "Content-Type": "application/json"}
	for _, body := range []string{
		`{"operation":"begin","run_id":"run-1","classification":"new_work","title":"t","type":"task","phase":"output"}`,
		`{"operation":"deliver","run_id":"run-1","disposition":"delivered","summary":"s","next_action":"none","remaining":[]}`,
	} {
		rec := workflowRequest(handler, body, machine, true, key)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		wf, _ := got["workflow"].(map[string]any)
		if got["ok"] != true || wf["code"] != "workflow_retired" || wf["recorded"] != false ||
			wf["authority"] != "none" || wf["status"] != float64(200) || wf["run_id"] != "run-1" ||
			wf["outbox_pending"] != float64(0) {
			t.Fatalf("answer %s", rec.Body)
		}
		// The keys the helper's readers look for are present, and empty.
		for _, k := range []string{"item_id", "project_id"} {
			if v, present := wf[k]; !present || v != nil {
				t.Fatalf("%s: %v (present %v)", k, v, present)
			}
		}
		if strings.Contains(rec.Body.String(), "_recorded") {
			t.Fatalf("an answer that reads as a receipt: %s", rec.Body)
		}
	}
	if w := b.Ledger.Store.Events.(*store.Store).Stats().Writes; w != writesBefore {
		t.Fatalf("the retired step wrote %d time(s)", w-writesBefore)
	}
	if d := svc.WorkflowRetired(); d.Calls != 2 || d.LastAt == 0 {
		t.Fatalf("counted %+v", d)
	}

	// What the Swift route refused is still refused, by the same sentence.
	rec := workflowRequest(handler, `{}`, machine, true, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Idempotency-Key are required") {
		t.Fatalf("no key: %d %s", rec.Code, rec.Body)
	}
	rec = workflowRequest(handler, `not json`, machine, true, key)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("not json: %d %s", rec.Code, rec.Body)
	}
	rec = workflowRequest(handler, `{}`, local, false, key)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no machine credential: %d %s", rec.Code, rec.Body)
	}
	if d := svc.WorkflowRetired(); d.Calls != 2 {
		t.Fatalf("a refused command was counted: %+v", d)
	}
}
