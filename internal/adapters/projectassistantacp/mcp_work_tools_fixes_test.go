package projectassistantacp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type workToolsFixesStub struct {
	mcpTestTools
	cancelled      *[]string
	closeErr       error
	readReportFile func(context.Context, string, string) (pa.WorkReportFileContent, error)
	projects       []app.ListedProject
	projectsErr    error
}

func (s workToolsFixesStub) CloseWork(_ context.Context, id string, round int) (pa.WorkLink, error) {
	if s.closeErr != nil {
		return pa.WorkLink{}, s.closeErr
	}
	return pa.WorkLink{TaskID: id, State: pa.WorkCompleted, ReportRound: round}, nil
}

func (s workToolsFixesStub) CancelWork(_ context.Context, id, reason, key string) (pa.WorkLink, error) {
	if s.cancelled != nil {
		*s.cancelled = append(*s.cancelled, id+"|"+reason+"|"+key)
	}
	return pa.WorkLink{
		TaskID:          id,
		State:           pa.WorkFailed,
		ReviewEndReason: "cancelled",
		Agent:           "codex",
		Model:           "gpt-5.4",
		Effort:          "high",
	}, nil
}

func (s workToolsFixesStub) WorkStatusWithSession(_ context.Context, taskID string) (app.WorkStatusView, error) {
	return app.WorkStatusView{
		WorkLink: pa.WorkLink{
			TaskID: taskID,
			State:  pa.WorkCompleted,
			Agent:  "codex",
			Model:  "gpt-5.4",
			Effort: "xhigh",
			ReportFiles: []pa.WorkReportFile{
				{Name: "summary.md", Bytes: 18, SHA256: strings.Repeat("a", 64)},
			},
		},
		Report: "Verified summary body.",
		Session: &pa.WorkSessionObservation{
			State:      "idle",
			LastOutput: "All checks green.",
		},
	}, nil
}

func (s workToolsFixesStub) WorkReceipt(_ context.Context, key string) (app.WorkReceipt, error) {
	link := pa.WorkLink{
		TaskID: "t-done",
		State:  pa.WorkCompleted,
		Agent:  "codex",
		Model:  "gpt-5.4",
		Effort: "xhigh",
	}
	return app.WorkReceipt{
		State:          app.WorkReceiptAccepted,
		IdempotencyKey: key,
		TaskID:         link.TaskID,
		Link:           &link,
		Report:         "Verified summary body.",
		Session: &pa.WorkSessionObservation{
			State:      "idle",
			LastOutput: "All checks green.",
		},
	}, nil
}

func (s workToolsFixesStub) ReadWorkReportFile(ctx context.Context, taskID, name string) (pa.WorkReportFileContent, error) {
	if s.readReportFile != nil {
		return s.readReportFile(ctx, taskID, name)
	}
	return pa.WorkReportFileContent{
		Name:    name,
		Bytes:   18,
		SHA256:  strings.Repeat("a", 64),
		Content: "# Summary\nAll ok.\n",
	}, nil
}

func (s workToolsFixesStub) ListProjects(_ context.Context) ([]app.ListedProject, error) {
	if s.projectsErr != nil {
		return nil, s.projectsErr
	}
	return s.projects, nil
}

func TestMCPMessageWorkSchemaCancelAndWorkStillExecuting(t *testing.T) {
	var cancelled []string
	stub := workToolsFixesStub{
		cancelled: &cancelled,
		closeErr:  &pa.Failure{Code: pa.WorkStillExecuting, Field: "work_still_executing"},
	}
	f := newMCPFixture(t, stub)
	f.initialize(t)

	// 1) Schema must not use cryptic oneOf/const:false and must explain mutual exclusivity.
	_, listBody := f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	foundMessageWork := false
	foundListProjects := false
	for _, tool := range listResp.Result.Tools {
		switch tool.Name {
		case "message_work":
			foundMessageWork = true
			rawSchema, _ := json.Marshal(tool.InputSchema)
			if bytes.Contains(rawSchema, []byte(`"oneOf"`)) || bytes.Contains(rawSchema, []byte(`"const":false`)) {
				t.Fatalf("message_work schema still uses cryptic oneOf/const:false: %s", rawSchema)
			}
			if !strings.Contains(tool.Description, "mutually exclusive") || !strings.Contains(tool.Description, "cancel: true") {
				t.Fatalf("message_work description missing mutual exclusivity/cancel guidance: %s", tool.Description)
			}
		case "list_projects":
			foundListProjects = true
		}
	}
	if !foundMessageWork || !foundListProjects {
		t.Fatalf("missing expected tools: message_work=%v list_projects=%v", foundMessageWork, foundListProjects)
	}

	// 2) Mutually exclusive mode combinations return clear work_message_mode_conflict.
	for _, args := range []map[string]any{
		{"task_id": "t1", "text": "hi", "close": true},
		{"task_id": "t1", "text": "hi", "cancel": true, "reason": "stop"},
		{"task_id": "t1", "close": true, "cancel": true, "reason": "stop"},
	} {
		_, body := f.post(t, mcpCall("message_work", args), nil)
		for _, want := range []string{`"isError":true`, `work_message_mode_conflict`, `mutually exclusive`} {
			if !bytes.Contains(body, []byte(want)) {
				t.Fatalf("mode conflict %v missing %q: %s", args, want, body)
			}
		}
	}

	// 3) close: true on executing child surfaces pa_work_still_executing with cancel hint.
	_, closeBody := f.post(t, mcpCall("message_work", map[string]any{"task_id": "t1", "close": true}), nil)
	for _, want := range []string{`"isError":true`, `pa_work_still_executing`, `cancel=true`} {
		if !bytes.Contains(closeBody, []byte(want)) {
			t.Fatalf("close executing child missing %q: %s", want, closeBody)
		}
	}

	// 4) cancel: true requires reason; valid cancel invokes CancelWork and returns cancelled link.
	_, noReasonBody := f.post(t, mcpCall("message_work", map[string]any{"task_id": "t1", "cancel": true}), nil)
	if !bytes.Contains(noReasonBody, []byte(`cancel_reason`)) {
		t.Fatalf("cancel without reason missing cancel_reason: %s", noReasonBody)
	}
	_, cancelBody := f.post(t, mcpCall("message_work", map[string]any{
		"task_id":         "t1",
		"cancel":          true,
		"reason":          "Worker never started",
		"idempotency_key": "cancel-k1",
	}), nil)
	for _, want := range []string{`"isError":false`, `\"state\":\"failed\"`, `\"review_end_reason\":\"cancelled\"`, `\"agent\":\"codex\"`, `\"model\":\"gpt-5.4\"`, `\"effort\":\"high\"`} {
		if !bytes.Contains(cancelBody, []byte(want)) {
			t.Fatalf("cancel response missing %q: %s", want, cancelBody)
		}
	}
	if len(cancelled) != 1 || cancelled[0] != "t1|Worker never started|cancel-k1" {
		t.Fatalf("cancelled calls = %v", cancelled)
	}
}

func TestMCPWorkStatusResolvedAgentReportFilesAndListProjects(t *testing.T) {
	stub := workToolsFixesStub{
		projects: []app.ListedProject{
			{ID: "proj-1", Name: "clawdline", DispatchProject: "clawdline", Current: true},
			{ID: "proj-2", Name: "service", DispatchProject: "/repo/a/service", ApprovalRequired: true, AmbiguousName: true},
		},
	}
	f := newMCPFixture(t, stub)
	f.initialize(t)

	// 1) work_status returns resolved agent/model/effort, report body, live last_output, and attached report_files metadata.
	_, statusBody := f.post(t, mcpCall("work_status", map[string]any{"task_id": "t-done"}), nil)
	for _, want := range []string{
		`"isError":false`,
		`\"agent\":\"codex\"`,
		`\"model\":\"gpt-5.4\"`,
		`\"effort\":\"xhigh\"`,
		`\"report\":\"Verified summary body.\"`,
		`\"last_output\":\"All checks green.\"`,
		`\"report_files\":[`,
		`\"name\":\"summary.md\"`,
	} {
		if !bytes.Contains(statusBody, []byte(want)) {
			t.Fatalf("work_status missing %q: %s", want, statusBody)
		}
	}

	// 1b) work_status(idempotency_key) returns the same report body and live last_output.
	_, receiptBody := f.post(t, mcpCall("work_status", map[string]any{"idempotency_key": "k-done"}), nil)
	for _, want := range []string{
		`"isError":false`,
		`\"state\":\"accepted\"`,
		`\"task_id\":\"t-done\"`,
		`\"report\":\"Verified summary body.\"`,
		`\"last_output\":\"All checks green.\"`,
	} {
		if !bytes.Contains(receiptBody, []byte(want)) {
			t.Fatalf("work_status(idempotency_key) missing %q: %s", want, receiptBody)
		}
	}

	// 2) work_status(task_id, report_file=...) reads verified attachment content.
	_, fileBody := f.post(t, mcpCall("work_status", map[string]any{"task_id": "t-done", "report_file": "summary.md"}), nil)
	for _, want := range []string{`"isError":false`, `\"name\":\"summary.md\"`, `# Summary`} {
		if !bytes.Contains(fileBody, []byte(want)) {
			t.Fatalf("work_status(report_file) missing %q: %s", want, fileBody)
		}
	}

	// 3) list_projects returns registered projects cleanly.
	_, projBody := f.post(t, mcpCall("list_projects", map[string]any{}), nil)
	for _, want := range []string{
		`"isError":false`,
		`\"name\":\"clawdline\"`,
		`\"dispatch_project\":\"clawdline\"`,
		`\"current\":true`,
		`\"name\":\"service\"`,
		`\"approval_required\":true`,
		`\"ambiguous_name\":true`,
		`\"dispatch_project\":\"/repo/a/service\"`,
	} {
		if !bytes.Contains(projBody, []byte(want)) {
			t.Fatalf("list_projects missing %q: %s", want, projBody)
		}
	}
}
