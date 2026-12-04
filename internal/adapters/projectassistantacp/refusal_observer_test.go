package projectassistantacp

import (
	"encoding/json"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLogToolRefusalNormalizesUnknownToolTarget(t *testing.T) {
	type recorded struct {
		botID, tool, code, field string
	}
	var got []recorded
	unregister := RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		got = append(got, recorded{botID: botID, tool: tool, code: code, field: field})
	})
	defer unregister()

	logToolRefusal("bot-alpha", "secret_prompt_injection_tool", refusal(pa.Invalid, "mcp_tool"))
	logToolRefusal("bot-alpha", "message_work", refusal(pa.ScopeDenied, "work_owner"))

	if len(got) != 2 {
		t.Fatalf("expected 2 observed refusals, got %d", len(got))
	}
	if got[0].tool != "(unknown_tool)" || got[0].code != string(pa.Invalid) || got[0].field != "mcp_tool" {
		t.Fatalf("expected unknown tool normalized to (unknown_tool), got %+v", got[0])
	}
	if got[1].tool != "message_work" || got[1].code != string(pa.ScopeDenied) || got[1].field != "work_owner" {
		t.Fatalf("expected known tool preserved, got %+v", got[1])
	}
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
	outSym := extract(t, mcpFailureResult("send_file", nil, refusal(pa.ScopeDenied, "output_symlink")))
	if outSym["field"] != "output_symlink" || !strings.Contains(outSym["reason"].(string), "symlink") {
		t.Fatalf("send_file output_symlink missing actionable reason: %#v", outSym)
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
