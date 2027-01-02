package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLogToolRefusalNormalizesUnknownToolTarget(t *testing.T) {
	type recorded struct {
		botID, tool, code, field string
	}
	var got []recorded
	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origWriter) })

	s := &ownedMCPServer{
		botID: "bot-alpha",
		onRefusal: func(botID, tool, code, field string) {
			got = append(got, recorded{botID: botID, tool: tool, code: code, field: field})
		},
	}

	const sensitiveTool = "secret_prompt_injection_tool_canary_9911"
	s.logToolRefusal(sensitiveTool, refusal(pa.Invalid, "mcp_tool"))
	s.logToolRefusal("message_work", refusal(pa.ScopeDenied, "work_owner"))

	if len(got) != 2 {
		t.Fatalf("expected 2 observed refusals, got %d", len(got))
	}
	if got[0].tool != "(unknown_tool)" || got[0].code != string(pa.Invalid) || got[0].field != "mcp_tool" {
		t.Fatalf("expected unknown tool normalized to (unknown_tool), got %+v", got[0])
	}
	if got[1].tool != "message_work" || got[1].code != string(pa.ScopeDenied) || got[1].field != "work_owner" {
		t.Fatalf("expected known tool preserved, got %+v", got[1])
	}
	logged := logBuf.String()
	if strings.Contains(logged, sensitiveTool) {
		t.Fatalf("daemon log leaked unknown tool name: %q", logged)
	}
	if !strings.Contains(logged, "bot tool (unknown_tool)") || !strings.Contains(logged, "bot tool message_work") {
		t.Fatalf("unexpected daemon log lines: %q", logged)
	}

	// Also verify end-to-end through handleToolsCall for an arbitrary unknown tool.
	logBuf.Reset()
	got = nil
	const httpSensitiveTool = "sensitive_user_data_tool_canary_7744"
	rawParams, err := json.Marshal(map[string]any{"name": httpSensitiveTool, "arguments": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	s.tools = mcpTestTools{}
	if _, err := s.handleToolsCall(context.Background(), rawParams); err != nil {
		t.Fatalf("handleToolsCall returned protocol error: %v", err)
	}
	if strings.Contains(logBuf.String(), httpSensitiveTool) {
		t.Fatalf("handleToolsCall leaked unknown tool name into daemon log: %q", logBuf.String())
	}
	if len(got) != 1 || got[0].tool != "(unknown_tool)" || got[0].code != string(pa.Unsupported) || got[0].field != "mcp_tool" {
		t.Fatalf("handleToolsCall observer mismatch: %+v", got)
	}
	_ = app.NativeTools(mcpTestTools{})
}

func TestMCPFailureResultIncludesActionableGuidance(t *testing.T) {
	extract := func(t *testing.T, raw any) map[string]any {
		t.Helper()
		wire, err := json.Marshal(raw)
		if err != nil {
			t.Fatalf("marshal tool result: %v", err)
		}
		var env struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(wire, &env); err != nil || len(env.Content) == 0 {
			t.Fatalf("decode tool envelope %s: %v", string(wire), err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(env.Content[0].Text), &out); err != nil {
			t.Fatalf("decode tool failure JSON %q: %v", env.Content[0].Text, err)
		}
		return out
	}

	outPath := extract(t, mcpFailureResult("publish_artifact", nil, refusal(pa.ScopeDenied, "output_path")))
	if outPath["field"] != "output_path" || !strings.Contains(outPath["reason"].(string), "working directory") {
		t.Fatalf("publish_artifact output_path missing actionable reason: %#v", outPath)
	}
	for _, tool := range []string{"send_file", "publish_artifact"} {
		outside := &pa.OutputSourceRefusal{
			Failure: &pa.Failure{Code: pa.ScopeDenied, Field: "output_path"},
			Scratch: "/synthetic/state/scratch/this-bot",
		}
		result := extract(t, mcpFailureResult(tool, nil, outside))
		if result["code"] != string(pa.ScopeDenied) || result["field"] != "output_path" ||
			!strings.Contains(result["reason"].(string), outside.Scratch) {
			t.Fatalf("%s outside result: %#v", tool, result)
		}
	}
	outSym := extract(t, mcpFailureResult("send_file", nil, refusal(pa.ScopeDenied, "output_symlink")))
	if outSym["field"] != "output_symlink" || !strings.Contains(outSym["reason"].(string), "symlink") {
		t.Fatalf("send_file output_symlink missing actionable reason: %#v", outSym)
	}
	for _, tc := range []struct {
		code  pa.ErrorCode
		field string
		want  string
	}{
		{pa.Invalid, "mcp_output", "does not accept name"},
		{pa.Invalid, "output_name", "omit title when updating"},
		{pa.Invalid, "artifact_html", "UTF-8 HTML"},
		{pa.CapacityFull, "output_bytes", "turns that allow regular file sharing"},
	} {
		got := extract(t, mcpFailureResult("publish_artifact", nil, refusal(tc.code, tc.field)))
		reason, _ := got["reason"].(string)
		if got["field"] != tc.field || !strings.Contains(reason, tc.want) {
			t.Fatalf("publish_artifact %s/%s missing actionable reason %q: %#v", tc.code, tc.field, tc.want, got)
		}
	}
	secret := extract(t, mcpFailureResult("save_progress", nil, refusal(pa.Invalid, "routine_progress_secret")))
	if secret["field"] != "routine_progress_secret" || !strings.Contains(secret["reason"].(string), "密碼") || !strings.Contains(secret["reason"].(string), "帳號") {
		t.Fatalf("save_progress routine_progress_secret missing trigger details: %#v", secret)
	}
	busyErr := &pa.Failure{Code: pa.CapacityFull, Field: "work_session_busy", RetryAfterSeconds: 5}
	busy := extract(t, mcpFailureResult("message_work", nil, busyErr))
	if busy["field"] != "work_session_busy" || busy["retry_after_seconds"] != float64(5) || !strings.Contains(busy["reason"].(string), "Do not spin-retry") {
		t.Fatalf("message_work work_session_busy missing anti-spin guidance or retry_after_seconds: %#v", busy)
	}
}
