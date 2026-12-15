package mcp

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type messageWorkTestTools struct {
	mcpTestTools
	sent     *[]string
	closed   *[]string
	failures map[string]*pa.Failure
}

func (t messageWorkTestTools) CloseWork(_ context.Context, id string, round int) (pa.WorkLink, error) {
	if failure := t.failures[id]; failure != nil {
		return pa.WorkLink{}, failure
	}
	if t.closed != nil {
		*t.closed = append(*t.closed, fmt.Sprintf("%s/%d", id, round))
	}
	return pa.WorkLink{TaskID: id, State: pa.WorkCompleted, ReportRound: round}, nil
}

func (t messageWorkTestTools) MessageWork(_ context.Context, taskID, text, key string) (pa.WorkMessageReceipt, error) {
	if failure := t.failures[taskID]; failure != nil {
		return pa.WorkMessageReceipt{}, failure
	}
	if taskID == "foreign-task" {
		return pa.WorkMessageReceipt{}, &pa.Failure{Code: pa.ScopeDenied, Field: "work_owner"}
	}
	*t.sent = append(*t.sent, taskID+"|"+key+"|"+text)
	return pa.WorkMessageReceipt{TaskID: taskID, IdempotencyKey: key, Stage: pa.WorkMessageDelivered, AcceptedAt: time.Unix(10, 0), DeliveredAt: time.Unix(11, 0)}, nil
}

func (t messageWorkTestTools) WorkStatusWithSession(_ context.Context, taskID string) (app.WorkStatusView, error) {
	return app.WorkStatusView{
		WorkLink: pa.WorkLink{TaskID: taskID, State: pa.WorkExecuting, ReportRound: 1, DeliveryUnknown: true},
		Session: &pa.WorkSessionObservation{
			State:               "idle",
			IdleSeconds:         185,
			ExpectedReportRound: 2,
			DeliveryUnknown:     true,
			LastOutput:          "Waiting for round 2 instructions.",
		},
	}, nil
}

func TestOwnedMCPWorkStatusIncludesLiveSessionObservation(t *testing.T) {
	f := newMCPFixture(t, messageWorkTestTools{})
	f.initialize(t)
	_, body := f.post(t, mcpCall("work_status", map[string]any{"task_id": "owned-task"}), nil)
	for _, want := range []string{
		`"isError":false`,
		`\"task_id\":\"owned-task\"`,
		`\"delivery_unknown\":true`,
		`\"session\":{`,
		`\"idle_seconds\":185`,
		`\"expected_report_round\":2`,
		`\"last_output\":\"Waiting for round 2 instructions.\"`,
	} {
		if !bytes.Contains(body, []byte(want)) {
			t.Fatalf("work_status response missing %s: %s", want, body)
		}
	}
}

// A close names the task and nothing else is required: report_round and an
// idempotency key may come along, and a missing round closes the current one.
// Text with a close is ambiguous and refused.
func TestOwnedMCPMessageWorkCloseNeedsOnlyTheTask(t *testing.T) {
	var closed []string
	f := newMCPFixture(t, messageWorkTestTools{closed: &closed})
	f.initialize(t)
	for _, args := range []map[string]any{
		{"task_id": "owned-task", "close": true, "report_round": 2, "text": "ambiguous"},
		{"task_id": "owned-task", "close": true, "report_round": pa.MaxWorkContinuations + 2},
	} {
		_, body := f.post(t, mcpCall("message_work", args), nil)
		if !bytes.Contains(body, []byte(`"isError":true`)) {
			t.Fatalf("accepted %v: %s", args, body)
		}
	}
	for _, args := range []map[string]any{
		{"task_id": "owned-task", "close": true},
		{"task_id": "owned-task", "close": true, "idempotency_key": "close-1"},
		{"task_id": "owned-task", "close": true, "report_round": 2},
	} {
		_, body := f.post(t, mcpCall("message_work", args), nil)
		if !bytes.Contains(body, []byte(`"isError":false`)) || !bytes.Contains(body, []byte(`\"state\":\"completed\"`)) {
			t.Fatalf("close %v: %s", args, body)
		}
	}
	if want := []string{"owned-task/0", "owned-task/0", "owned-task/2"}; fmt.Sprint(closed) != fmt.Sprint(want) {
		t.Fatalf("closed %v, want %v", closed, want)
	}
}

// message_work is listed with its limits, routes only task_id/text/key to the
// host, reports the delivered stage, and refuses oversize text before the host.
func TestOwnedMCPMessageWorkRoutesOnlyTheTaskAndReportsItsStage(t *testing.T) {
	var sent []string
	f := newMCPFixture(t, messageWorkTestTools{sent: &sent})
	f.initialize(t)
	_, list := f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	if !bytes.Contains(list, []byte(`"message_work"`)) || !bytes.Contains(list, []byte("not as the user's authorization")) {
		t.Fatalf("message_work is not described: %s", list)
	}
	_, b := f.post(t, mcpCall("message_work", map[string]any{"task_id": "owned-task", "text": "Look at the backend first.", "idempotency_key": "k1"}), nil)
	if !bytes.Contains(b, []byte(`"isError":false`)) || !bytes.Contains(b, []byte(`\"stage\":\"delivered\"`)) {
		t.Fatalf("delivered answer: %s", b)
	}
	if len(sent) != 1 || sent[0] != "owned-task|k1|Look at the backend first." {
		t.Fatalf("host received %v", sent)
	}
	for _, args := range []map[string]any{
		{"task_id": "owned-task", "text": strings.Repeat("x", pa.MaxWorkMessageBytes+1), "idempotency_key": "k2"},
		{"task_id": "owned-task", "text": "hi"},
		{"task_id": "owned-task", "text": "hi", "idempotency_key": "k3", "terminal": "%1"},
	} {
		_, b = f.post(t, mcpCall("message_work", args), nil)
		if !bytes.Contains(b, []byte(`"isError":true`)) {
			t.Fatalf("accepted %v: %s", args, b)
		}
	}
	_, b = f.post(t, mcpCall("message_work", map[string]any{"task_id": "foreign-task", "text": "hi", "idempotency_key": "k4"}), nil)
	if !bytes.Contains(b, []byte(string(pa.ScopeDenied))) || !bytes.Contains(b, []byte("work_owner")) {
		t.Fatalf("foreign refusal lost its field: %s", b)
	}
	if len(sent) != 1 {
		t.Fatalf("refused calls reached the host: %v", sent)
	}
}

func TestOwnedMCPMessageWorkExplainsHowToRecover(t *testing.T) {
	f := newMCPFixture(t, messageWorkTestTools{failures: map[string]*pa.Failure{
		"pending":     {Code: pa.OutcomeUnknown, Field: "work_message_pending", RetryAfterSeconds: 1},
		"unconfirmed": {Code: pa.ExecutionEffectUnknown, Field: "work_message_delivery_unconfirmed"},
	}})
	f.initialize(t)
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"pending", []string{`\"field\":\"work_message_pending\"`, `\"retry_after_seconds\":1`, "same idempotency_key and text"}},
		{"unconfirmed", []string{`\"code\":\"execution_effect_unknown\"`, "Check the Session before sending anything again"}},
	} {
		_, body := f.post(t, mcpCall("message_work", map[string]any{"task_id": tc.id, "text": "Check this.", "idempotency_key": "k"}), nil)
		for _, want := range tc.want {
			if !bytes.Contains(body, []byte(want)) {
				t.Errorf("%s: missing %q in %s", tc.id, want, body)
			}
		}
	}
}

func TestOwnedMCPMessageWorkCloseUnlandedCommitExplainsNextSteps(t *testing.T) {
	f := newMCPFixture(t, messageWorkTestTools{failures: map[string]*pa.Failure{
		"unmerged": {Code: pa.ReadOnly, Field: "work_commit_not_on_target"},
		"pending":  {Code: pa.ReadOnly, Field: "work_landing_pending"},
		"moved":    {Code: pa.ReadOnly, Field: "work_branch_moved"},
		"unknown":  {Code: pa.ReadOnly, Field: "work_landing_unknown"},
	}})
	f.initialize(t)
	for _, tc := range []struct {
		id    string
		field string
		want  []string
	}{
		{"unmerged", "work_commit_not_on_target", []string{"clawdline task land", "abandoned", "branch stays preserved", "記錄放棄", "分支仍會保留", "Root Session"}},
		{"pending", "work_landing_pending", []string{"clawdline task land", "abandoned", "branch stays preserved", "記錄放棄", "分支仍會保留"}},
		{"moved", "work_branch_moved", []string{"clawdline task land", "abandoned", "nothing_to_land", "記錄放棄", "分支仍會保留"}},
		{"unknown", "work_landing_unknown", []string{"clawdline task land", "abandoned", "記錄放棄", "分支仍會保留"}},
	} {
		_, body := f.post(t, mcpCall("message_work", map[string]any{"task_id": tc.id, "close": true}), nil)
		for _, want := range append([]string{`"isError":true`, `\"field\":\"` + tc.field + `\"`}, tc.want...) {
			if !bytes.Contains(body, []byte(want)) {
				t.Errorf("%s: missing %q in %s", tc.id, want, body)
			}
		}
	}
}
