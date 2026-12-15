package projectassistantacp

import (
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestParseCLILoginStatusCoversClaudeAndCodex(t *testing.T) {
	cases := []struct {
		name      string
		agent     pa.Agent
		data      string
		exit      int
		want      string
		wantError bool
	}{
		{name: "claude signed in", agent: pa.ClaudeCode, data: `{"loggedIn":true}`, exit: 0, want: "signed_in"},
		{name: "claude signed out", agent: pa.ClaudeCode, data: `{"loggedIn":false}`, exit: 0, want: "signed_out"},
		{name: "claude signed out nonzero", agent: pa.ClaudeCode, data: `{"loggedIn":false}`, exit: 1, want: "signed_out"},
		{name: "claude true nonzero is unknown", agent: pa.ClaudeCode, data: `{"loggedIn":true}`, exit: 1, want: "unknown", wantError: true},
		{name: "claude malformed json", agent: pa.ClaudeCode, data: `not-json`, exit: 0, want: "unknown", wantError: true},
		{name: "codex exit 0 signed in", agent: pa.Codex, exit: 0, want: "signed_in"},
		{name: "codex exit 1 signed out", agent: pa.Codex, exit: 1, want: "signed_out"},
		{name: "codex exit 2 unknown", agent: pa.Codex, exit: 2, want: "unknown", wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCLILoginStatus(tc.agent, []byte(tc.data), tc.exit)
			if got != tc.want || (err != nil) != tc.wantError {
				t.Fatalf("parseCLILoginStatus(%s, %q, %d) = (%q, %v), want (%q, err=%v)", tc.agent, tc.data, tc.exit, got, err, tc.want, tc.wantError)
			}
		})
	}
}
