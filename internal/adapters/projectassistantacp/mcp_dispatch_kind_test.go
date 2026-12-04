package projectassistantacp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A Bot's own dispatch_work call is the one that can name a kind, so it is
// marked for the broker's kind requirement.
func TestDispatchWorkCallRequiresAKind(t *testing.T) {
	_, ctx, err := decodeDispatchWork(context.Background(), []byte(`{"idempotency_key":"k","brief":"b","claims":[]}`))
	if err != nil || !pa.DispatchKindRequired(ctx) {
		t.Fatalf("dispatch_work ctx requires kind = %v, %v", pa.DispatchKindRequired(ctx), err)
	}
	if pa.DispatchKindRequired(context.Background()) {
		t.Fatal("a context without a tool call requires a kind")
	}
}

// The refusal hands the Bot the kinds to pick from and how to resend.
func TestDispatchKindRefusalCarriesTheChoices(t *testing.T) {
	allowed := "設計版面 (UI/UX); none (no kind fits; runs the default agent)"
	out := mcpFailureResult("dispatch_work", json.RawMessage(`{}`), &pa.Failure{Code: pa.Invalid, Field: "dispatch_kind", Allowed: allowed})
	text := out.(map[string]any)["content"].([]any)[0].(map[string]string)["text"]
	var got map[string]string
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if got["field"] != "dispatch_kind" || got["allowed"] != allowed || !strings.Contains(got["reason"], "kind set to that name exactly") {
		t.Fatalf("refusal = %v", got)
	}
}
