package session

import "testing"

func TestReportCloseCompatibilityAndAdmission(t *testing.T) {
	const reason = "  等派工者確認\nKeep this verbatim.  "
	got, err := ParseReportClose([]byte(`{"decision":"keep","reason":"  等派工者確認\nKeep this verbatim.  ","until":"landing"}`))
	if err != nil || got.Reason != reason || !ReportCloseAllowsCheck(got) {
		t.Fatalf("close = %+v, %v", got, err)
	}
	missing, err := ParseReportClose(nil)
	if err != nil || missing.Decision != "keep" || missing.Reason != "not stated" ||
		!missing.Unstated || ReportCloseAllowsCheck(missing) {
		t.Fatalf("missing = %+v, %v", missing, err)
	}
	for _, raw := range []string{"null", "{}", `{"decision":"keep"}`, `{"decision":"keep","reason":"  "}`,
		`{"decision":"ready","reason":"Done"}`, `{"decision":"ready","until":"landing"}`,
		`{"decision":"keep","reason":"later","unstated":true}`, `{"decision":"keep","reason":"later","until":"review"}`} {
		if _, err := ParseReportClose([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
