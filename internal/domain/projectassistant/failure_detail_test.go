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

	fakeToken := "sk-" + "ant-" + strings.Repeat("x", 16)
	raw := "API Error: Opus safeguards flagged this message (https://www.anthropic.com/safety)\nAuthorization: Bearer " + fakeToken + " at /Users/alice/code/app"
	got := SanitizeFailureDetail(raw)
	if !strings.Contains(got, "https://www.anthropic.com/safety") {
		t.Fatalf("expected safety URL preserved, got %q", got)
	}
	if strings.Contains(got, fakeToken) || strings.Contains(got, "alice") {
		t.Fatalf("expected secret and local user redacted, got %q", got)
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
