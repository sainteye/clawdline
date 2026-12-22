package projectassistant

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFailureDetailRedactsAndBounds(t *testing.T) {
	if got := SanitizeFailureDetail("   \n\t "); got != "" {
		t.Fatalf("blank input = %q", got)
	}

	// Test opaque non-prefixed secrets across headers, JSON, query/env, and URL userinfo.
	opaque := func(tag string) string { return "val-" + tag + "-" + strings.Repeat("7", 8) }
	for _, tc := range []struct {
		name   string
		input  string
		secret string
	}{
		{"auth-bearer", "API Error: Authorization: " + "Bearer " + opaque("auth"), opaque("auth")},
		{"standalone-bearer", "Rejected " + "Bearer " + opaque("solo"), opaque("solo")},
		{"basic-header", "HTTP 401 " + "Basic " + opaque("basic"), opaque("basic")},
		{"json-api-key", `{"error":{"api_key":"` + opaque("json") + `"}}`, opaque("json")},
		{"access-token-query", "failed at https://api.example.com/v1?access_token=" + opaque("query") + "&x=1", opaque("query")},
		{"quoted-password", `auth failed: "password": "` + opaque("pw") + ` phrase"`, opaque("pw")},
		{"url-userinfo", "dial failed https://alice:" + opaque("url") + "@proxy.example.com/path", opaque("url")},
		{"prefixed-token", "header " + "sk-" + "ant-" + strings.Repeat("x", 16), strings.Repeat("x", 16)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeFailureDetail(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("secret leaked in %q", got)
			}
		})
	}

	raw := "API Error: Opus safeguards flagged this message (https://www.anthropic.com/safety) at /Users/alice/code/app"
	got := SanitizeFailureDetail(raw)
	if !strings.Contains(got, "https://www.anthropic.com/safety") {
		t.Fatalf("expected safety URL preserved, got %q", got)
	}
	if strings.Contains(got, "alice") {
		t.Fatalf("expected local user redacted, got %q", got)
	}

	long := strings.Repeat("安全審查拒絕", 80)
	bounded := SanitizeFailureDetail(long)
	if len(bounded) > MaxFailureDetailBytes {
		t.Fatalf("len=%d exceeds MaxFailureDetailBytes=%d", len(bounded), MaxFailureDetailBytes)
	}
	if !utf8.ValidString(bounded) || !strings.HasSuffix(bounded, "…") {
		t.Fatalf("expected valid UTF-8 with ellipsis, got %q", bounded)
	}
}

func TestSettleUnknownPreservesFailureDetail(t *testing.T) {
	turn := Turn{
		ID:        "t1",
		MessageID: "m1",
		State:     TurnUnknown,
		Failure: &Failure{
			Code:   ExecutionEffectUnknown,
			Field:  "prompt_refusal",
			Detail: "API Error: safeguards stopped after tool call",
		},
	}
	settled, err := turn.SettleUnknown("acknowledged")
	if err != nil {
		t.Fatalf("SettleUnknown: %v", err)
	}
	if settled.State != TurnFailed || settled.Failure == nil || settled.Failure.Field != "acknowledged" ||
		settled.Failure.Detail != "API Error: safeguards stopped after tool call" {
		t.Fatalf("unexpected settled turn: %+v", settled)
	}
}
