package transcript

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// claudeAPIError is the record Claude Code writes when the provider refused a
// turn, in the shape it writes it (version 2.1.x): a synthetic assistant
// message marked isApiErrorMessage, with the provider's own sentence.
func claudeAPIError(text string, status string) string {
	return `{"type":"assistant","timestamp":"2026-12-10T02:00:00.000Z","isApiErrorMessage":true,"error":"authentication_failed","apiErrorStatus":` + status +
		`,"message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":` + jsonString(text) + `}],"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n"
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestClaudeSignInTextIsNarrow(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		// The reported case, and the other sign-in sentences Claude Code 2.1.345 carries.
		{"Please run /login · API Error: 401 OAuth access token is invalid.", true},
		{"Failed to authenticate. API Error: 401 OAuth access token has expired. Re-authenticate to continue.", true},
		{"Failed to authenticate: this login reached its time limit and cannot be renewed. Run `claude auth login` to sign in again, or use `claude setup-token` and set CLAUDE_CODE_OAUTH_TOKEN for unattended jobs", true},
		{"Failed to authenticate: OAuth session expired and could not be refreshed", true},
		{"Failed to authenticate: OAuth token revoked. Please log in again or contact your administrator.", true},
		{"Not logged in · Please run /login", true},
		{"Invalid API key · Please run /login", true},
		// A Cloudflare challenge also says "Please run /login", but signing in does not fix it.
		{"Please run /login · API Error: 403 Attention Required! | Cloudflare", false},
		{"You've hit your weekly limit · resets 4am (Asia/Taipei)", false},
		{"API Error: Server error mid-response. The response above may be incomplete.", false},
		{"API Error: 401 Unauthorized", false},
		{"The endpoint answered 401 Unauthorized, so the token in .env is wrong.", false},
	} {
		if got := claudeSignInText(tc.text); got != tc.want {
			t.Errorf("claudeSignInText(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestCodexSignInTextIsNarrow(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		// codex-cli 0.166.0's refresh failures (codex-rs auth).
		{"Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again.", true},
		{"Your access token could not be refreshed because your refresh token was already used. Please log out and sign in again.", true},
		{"Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again.", true},
		{"Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again.", true},
		{"Your access token could not be refreshed. Please log out and sign in again.", true},
		{"ChatGPT account ID not available, please re-run `codex login`", true},
		{"Codex account has no refresh token; sign in again", true},
		{"unexpected status 401 Unauthorized: Missing bearer or basic authentication in header", false},
		{"Sign in again", false},
		{"Selected model is at capacity. Please try a different model.", false},
	} {
		if got := codexSignInText(tc.text); got != tc.want {
			t.Errorf("codexSignInText(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestClaudeSignInFailureNeedsAttentionUntilAReply(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"
	id := "c6000009-0000-4000-8000-000000000009"
	path := ClaudePath(home, cwd, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	user := `{"type":"user","timestamp":"2026-12-10T01:59:59.000Z","message":{"role":"user","content":"hello"}}` + "\n"
	failure := claudeAPIError("Please run /login · API Error: 401 OAuth access token is invalid.", "401")
	reply := `{"type":"assistant","timestamp":"2026-12-10T02:01:00.000Z","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"Hi"}],"usage":{"input_tokens":3,"output_tokens":1}}}` + "\n"
	quoted := `{"type":"assistant","timestamp":"2026-12-10T02:01:00.000Z","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"It said: Please run /login · API Error: 401 OAuth access token is invalid."}],"usage":{"input_tokens":3,"output_tokens":1}}}` + "\n"
	sidechain := `{"type":"assistant","isSidechain":true,"timestamp":"2026-12-10T02:01:00.000Z","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"Sub"}]}}` + "\n"
	row := claudeSession(cwd, id)
	for _, tc := range []struct {
		name, body string
		want       session.ProviderBlock
	}{
		{"the reported failure", user + failure, session.ProviderBlockSignInRequired},
		{"sent again, failed again", user + failure + user + failure, session.ProviderBlockSignInRequired},
		{"sent again, not answered yet", user + failure + user, session.ProviderBlockSignInRequired},
		{"a sidechain does not answer", user + failure + sidechain, session.ProviderBlockSignInRequired},
		{"a reply clears it", user + failure + user + reply, ""},
		{"a quoted error is prose", user + quoted, ""},
		{"Cloudflare is not a sign-in", user + claudeAPIError("Please run /login · API Error: 403 Attention Required! | Cloudflare", "403"), ""},
		{"a limit is not a sign-in", user + claudeAPIError("You've hit your weekly limit · resets 4am (Asia/Taipei)", "429"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 { // The cached result keeps the same answer.
				if got := h.LastActivity(context.Background(), row).ProviderBlock; got != tc.want {
					t.Fatalf("block = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestCodexSignInFailureNeedsAttentionUntilANewTurn(t *testing.T) {
	h, home := claudeHost(t)
	id := "c600000a-0000-4000-8000-00000000000a"
	path := filepath.Join(home, ".codex", "sessions", "rollout-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	failure := `{"timestamp":"2026-12-10T02:00:00.000Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":null,"error":{"message":"Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again."}}}` + "\n"
	row := session.Session{Assistant: session.AssistantCodex, ConversationID: id}
	for _, tc := range []struct {
		name, body string
		want       session.ProviderBlock
	}{
		{"refresh failure", failure, session.ProviderBlockSignInRequired},
		{"generic 401", `{"type":"event_msg","payload":{"type":"task_complete","error":{"codex_error_info":"unauthorized","message":"unexpected status 401 Unauthorized"}}}` + "\n", ""},
		{"next turn", failure + `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := h.LastActivity(context.Background(), row).ProviderBlock; got != tc.want {
				t.Fatalf("block = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAntigravitySignInFailureIsTheNewestModelStep(t *testing.T) {
	_, path := antigravityTestPath(t)
	failed := antigravityTestRow(1, "MODEL", "PLANNER_RESPONSE", "", map[string]any{"status": "ERROR", "error": "authentication expired; please sign in again"})
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"expired sign-in", antigravityTestUser(0, "hi") + failed, true},
		{"a later answer clears it", antigravityTestUser(0, "hi") + failed + antigravityTestPlanner(2, "Hello", 1, 1, 0), false},
		{"another error is not a sign-in", antigravityTestUser(0, "hi") + antigravityTestRow(1, "MODEL", "PLANNER_RESPONSE", "", map[string]any{"error": "HTTP 401 from tool"}), false},
		{"prose is not an error", antigravityTestUser(0, "hi") + antigravityTestPlanner(1, "authentication expired; please sign in again", 1, 1, 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeAntigravityTest(t, path, tc.body)
			info, err := ReadAntigravityInfo(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.SignInRequired != tc.want {
				t.Fatalf("SignInRequired = %v, want %v", info.SignInRequired, tc.want)
			}
		})
	}
	for _, s := range []string{"not signed in; run 'agy login' to sign in", "OAuth session expired or revoked", "Authentication required. Please visit the URL to log in:"} {
		if !antigravitySignInText(s) {
			t.Errorf("antigravitySignInText(%q) = false", s)
		}
	}
	if antigravitySignInText("Not signed in to github.com. Set GH_TOKEN or run 'gh auth login'.") {
		t.Error("a GitHub sign-in counted as Antigravity's")
	}
}
