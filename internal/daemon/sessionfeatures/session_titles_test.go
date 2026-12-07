package sessionfeatures

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A title chosen in Session Info is durable in this daemon's own config, is
// the first label rung on the fleet list, and clearing it reveals the title the
// conversation had before. Nothing is written to the retired app's store.
func TestASessionTitleIsSavedShownAndCleared(t *testing.T) {
	item := session.Session{
		ID: "%41", TTY: "ttys041", Backend: session.BackendTmux,
		Assistant: session.AssistantCodex, State: session.StateIdle,
		Label: "Original title", Rungs: session.LabelRungs{Conversation: "Original title"},
	}
	s, router := serviceForTitle(t, item)

	rec := router.title("title", item.ID, "title-1", `{"title":"  Release\n  helper  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var saved contract.SessionTitleReply
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Release helper" || saved.DisplayTitle != "Release helper" ||
		!saved.LocalApplied || saved.Downstream != "local_only" || saved.DownstreamSynced {
		t.Fatalf("save = %+v", saved)
	}

	v, err := nextconfig.Open(s.dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	rows := ownSessionTitles(v, time.Now())
	if len(rows) != 1 || rows[0].Title != "Release helper" || rows[0].TerminalID != item.ID {
		t.Fatalf("stored rows = %+v", rows)
	}
	if label := s.SessionDisplayLabel(t.Context(), item); label != "Release helper" {
		t.Fatalf("display label = %q", label)
	}

	cleared := router.title("title", item.ID, "title-2", `{"title":" \t "}`)
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", cleared.Code, cleared.Body)
	}
	var answer contract.SessionTitleReply
	if err := json.Unmarshal(cleared.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Title != "" || answer.DisplayTitle != "Original title" {
		t.Fatalf("clear = %+v", answer)
	}
	v, _ = nextconfig.Open(s.dir).Read()
	if rows := ownSessionTitles(v, time.Now()); len(rows) != 0 {
		t.Fatalf("clear retained %+v", rows)
	}
}

func TestSmartTitleUsesOneReceiptedTurnAndSavesItsAnswer(t *testing.T) {
	item := session.Session{ID: "%43", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "conversation-43", State: session.StateIdle,
		Label: "Before", Rungs: session.LabelRungs{Conversation: "Before"}}
	s, router := serviceForTitle(t, item)
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"auto_name_assistant": "claude"}); err != nil {
		t.Fatal(err)
	}
	s.firstSessionRequest = func(got session.Session) (string, error) {
		if got.ID != item.ID {
			t.Fatalf("read first request from %q", got.ID)
		}
		return strings.Repeat("界", 2000) + " trailing words", nil
	}
	s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
	runs := 0
	s.nameSession = func(_ context.Context, text, assistant string) (string, error) {
		runs++
		if assistant != "claude" {
			t.Fatalf("assistant = %q", assistant)
		}
		// The opening request gets a third of the naming budget; the tags
		// around it are the only other bytes.
		if len([]byte(text)) > int(capacity.Default(capacity.NamingContextBytes))/3+64 {
			t.Fatalf("naming input was not capped: %d bytes", len([]byte(text)))
		}
		return "  Release\n helper  ", nil
	}
	first := router.title("smart-title", item.ID, "smart-1", `{}`)
	again := router.title("smart-title", item.ID, "smart-1", `{}`)
	if first.Code != http.StatusOK || again.Code != http.StatusOK {
		t.Fatalf("answers = %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if runs != 1 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("runs=%d replay=%q", runs, again.Header().Get("Idempotent-Replayed"))
	}
	var answer contract.SessionTitleReply
	if err := json.Unmarshal(first.Body.Bytes(), &answer); err != nil || answer.Title != "Release helper" || answer.DisplayTitle != "Release helper" {
		t.Fatalf("answer = %+v (%v)", answer, err)
	}
	values, err := nextconfig.Open(s.dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	rows := ownSessionTitles(values, time.Now())
	if len(rows) != 1 || rows[0].Title != "Release helper" {
		t.Fatalf("stored rows = %+v", rows)
	}
}

func TestSmartTitleRefusesBeforeSpendingWithoutAFirstRequestOrReceipt(t *testing.T) {
	item := session.Session{ID: "%44", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "conversation-44", State: session.StateIdle}
	s, router := serviceForTitle(t, item)
	runs := 0
	s.nameSession = func(context.Context, string, string) (string, error) {
		runs++
		return "Should not run", nil
	}
	s.firstSessionRequest = func(session.Session) (string, error) { return "", transcript.ErrNotFound }
	if rec := router.title("smart-title", item.ID, "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing receipt = %d %s", rec.Code, rec.Body)
	}
	if rec := router.title("smart-title", item.ID, "smart-empty", `{}`); rec.Code != http.StatusConflict || codeOf(t, rec) != "conversation_empty" {
		t.Fatalf("empty conversation = %d %s", rec.Code, rec.Body)
	}
	if runs != 0 {
		t.Fatalf("refused requests spent %d model turns", runs)
	}
}

func TestSmartTitleFailureDoesNotReplaceTheExistingName(t *testing.T) {
	item := session.Session{ID: "%45", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "conversation-45", State: session.StateIdle,
		Label: "Keep me", Rungs: session.LabelRungs{Conversation: "Keep me"}}
	s, router := serviceForTitle(t, item)
	s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
	s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
	s.nameSession = func(context.Context, string, string) (string, error) { return "", errors.New("provider unavailable") }
	rec := router.title("smart-title", item.ID, "smart-fail", `{}`)
	if rec.Code != http.StatusBadGateway || codeOf(t, rec) != "naming_failed" {
		t.Fatalf("failure = %d %s", rec.Code, rec.Body)
	}
	if values, err := nextconfig.Open(s.dir).Read(); err != nil || values.Exists {
		t.Fatalf("failed naming changed settings: exists=%v err=%v", values.Exists, err)
	}
}

func TestSmartTitleSaysWhenTheAssistantIsOutOfQuota(t *testing.T) {
	item := session.Session{ID: "%46", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "conversation-46", State: session.StateIdle}
	s, router := serviceForTitle(t, item)
	s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
	s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
	s.nameSession = func(context.Context, string, string) (string, error) {
		return "", fmt.Errorf("%w: exit status 1", planner.ErrOutOfQuota)
	}
	rec := router.title("smart-title", item.ID, "smart-quota", `{}`)
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "namer_out_of_quota" {
		t.Fatalf("out of quota = %d %s", rec.Code, rec.Body)
	}
}

func TestAnOverlongSessionTitleChangesNothing(t *testing.T) {
	item := session.Session{ID: "%42", Backend: session.BackendTmux, State: session.StateIdle}
	s, router := serviceForTitle(t, item)

	limit := int(capacity.Default(capacity.SessionTitleCharacters))
	body, _ := json.Marshal(contract.SessionTitleRequest{Title: strings.Repeat("界", limit+1)})
	rec := router.title("title", item.ID, "title-long", string(body))
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != "bad_request" {
		t.Fatalf("overlong: %d %s", rec.Code, rec.Body)
	}
	if v, err := nextconfig.Open(s.dir).Read(); err != nil || v.Exists {
		t.Fatalf("the refused write touched config: exists=%v err=%v", v.Exists, err)
	}
}

func TestSessionTitleRowsExpireAndKeepTheNewestBound(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	old := ownrecords.Seconds(float64(now.Add(-91 * 24 * time.Hour).Unix()))
	newer := ownrecords.Seconds(float64(now.Add(-time.Hour).Unix()))
	rows := []ownrecords.SessionTitle{
		{Title: "expired", TerminalID: "%1", UpdatedAt: &old},
		{Title: "kept", TerminalID: "%2", UpdatedAt: &newer},
	}
	raw, _ := json.Marshal(rows)
	v := nextconfig.Values{Exists: true, Raw: map[string]json.RawMessage{sessionTitlesKey: raw}}
	got := ownSessionTitles(v, now)
	if len(got) != 1 || got[0].Title != "kept" {
		t.Fatalf("rows = %+v", got)
	}
}

// `auto` asks Claude Code first and Codex once if the first answer is unusable.
// It preserves the distinction between exhausted accounts and other failures.
func TestAutoNamingTriesTheOtherAssistantAfterAnUnusableAnswer(t *testing.T) {
	quota := fmt.Errorf("%w: exit status 1", planner.ErrOutOfQuota)
	cases := []struct {
		name    string
		answers map[string]error
		code    string
		asked   string
		namedBy string
	}{
		{"claude answers", map[string]error{"claude": nil, "codex": nil}, "", "claude", "claude"},
		{"claude out of usage", map[string]error{"claude": quota, "codex": nil}, "", "claude,codex", "codex"},
		{"claude not installed", map[string]error{"claude": planner.ErrNoPlanner, "codex": nil}, "", "claude,codex", "codex"},
		{"claude failed", map[string]error{"claude": errors.New("stream closed"), "codex": nil}, "", "claude,codex", "codex"},
		{"both failed", map[string]error{"claude": errors.New("stream closed"), "codex": errors.New("bad JSON")}, "naming_failed", "claude,codex", ""},
		{"failed then exhausted", map[string]error{"claude": errors.New("stream closed"), "codex": quota}, "naming_failed", "claude,codex", ""},
		{"both out of usage", map[string]error{"claude": quota, "codex": quota}, "namer_out_of_quota", "claude,codex", ""},
		{"one out, one missing", map[string]error{"claude": quota, "codex": planner.ErrNoPlanner}, "namer_out_of_quota", "claude,codex", ""},
		{"neither installed", map[string]error{"claude": planner.ErrNoPlanner, "codex": planner.ErrNoPlanner}, "no_namer", "claude,codex", ""},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			item := session.Session{ID: fmt.Sprintf("%%%d", 60+i), Backend: session.BackendTmux, Assistant: session.AssistantCodex,
				ConversationID: fmt.Sprintf("conversation-%d", 60+i), State: session.StateIdle}
			s, router := serviceForTitle(t, item)
			if _, err := nextconfig.Open(s.dir).Set(map[string]any{"auto_name_assistant": "auto"}); err != nil {
				t.Fatal(err)
			}
			s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
			s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
			var asked []string
			s.nameSession = func(_ context.Context, _ string, assistant string) (string, error) {
				asked = append(asked, assistant)
				if err := c.answers[assistant]; err != nil {
					return "", err
				}
				return "Named by " + assistant, nil
			}
			rec := router.title("smart-title", item.ID, "smart-auto", `{}`)
			if got := strings.Join(asked, ","); got != c.asked {
				t.Fatalf("asked %q, want %q", got, c.asked)
			}
			if c.code != "" {
				if codeOf(t, rec) != c.code {
					t.Fatalf("answer = %d %s, want %s", rec.Code, rec.Body, c.code)
				}
				return
			}
			var answer contract.SessionTitleReply
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &answer) != nil ||
				string(answer.NamedBy) != c.namedBy || answer.Title != "Named by "+c.namedBy {
				t.Fatalf("answer = %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestAutoNamingRetriesAnInvalidTitleButAChosenAssistantDoesNot(t *testing.T) {
	for _, choice := range []string{"auto", "claude"} {
		t.Run(choice, func(t *testing.T) {
			item := session.Session{ID: "%71", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
				ConversationID: "conversation-71", State: session.StateIdle}
			s, router := serviceForTitle(t, item)
			if _, err := nextconfig.Open(s.dir).Set(map[string]any{"auto_name_assistant": choice}); err != nil {
				t.Fatal(err)
			}
			s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
			s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
			var asked []string
			s.nameSession = func(_ context.Context, _ string, assistant string) (string, error) {
				asked = append(asked, assistant)
				if assistant == "claude" {
					return "  ", nil
				}
				return "Usable title", nil
			}
			rec := router.title("smart-title", item.ID, "smart-invalid", `{}`)
			if choice == "auto" {
				var answer contract.SessionTitleReply
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &answer) != nil ||
					answer.Title != "Usable title" || string(answer.NamedBy) != "codex" || strings.Join(asked, ",") != "claude,codex" {
					t.Fatalf("auto answer = %d %s, asked=%v", rec.Code, rec.Body, asked)
				}
				return
			}
			if rec.Code != http.StatusBadGateway || codeOf(t, rec) != "naming_failed" || strings.Join(asked, ",") != "claude" {
				t.Fatalf("chosen assistant answer = %d %s, asked=%v", rec.Code, rec.Body, asked)
			}
		})
	}
}

// A terminal reused by a second conversation keeps the first conversation's
// name: the rows are keyed by conversation, and only a row without one falls
// back to the terminal address.
func TestSessionTitlesFollowConversationWhenTerminalIsReused(t *testing.T) {
	first := session.Session{ID: "%1", ConversationID: "conv-first", Assistant: session.AssistantCodex}
	second := session.Session{ID: "%1", ConversationID: "conv-second", Assistant: session.AssistantCodex}
	s, _ := testService(t)
	now := time.Now()
	if _, err := s.SaveSessionTitle(first, "First name", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSessionTitle(second, "Second name", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSessionTitle(first, "First renamed", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	v, err := nextconfig.Open(s.dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range ownSessionTitles(v, now.Add(3*time.Second)) {
		if row.SessionID == nil {
			t.Fatalf("row without conversation: %+v", row)
		}
		if _, dup := got[*row.SessionID]; dup {
			t.Fatalf("two rows for %s", *row.SessionID)
		}
		got[*row.SessionID] = row.Title
	}
	if len(got) != 2 || got["conv-first"] != "First renamed" || got["conv-second"] != "Second name" {
		t.Fatalf("titles = %+v", got)
	}

	// A legacy row has no conversation and is still replaced by its terminal.
	legacy := session.Session{ID: "%9", Assistant: session.AssistantCodex}
	if _, err := s.SaveSessionTitle(legacy, "Old", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSessionTitle(legacy, "New", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	v, _ = nextconfig.Open(s.dir).Read()
	var legacyTitles []string
	for _, row := range ownSessionTitles(v, now.Add(3*time.Second)) {
		if row.TerminalID == "%9" {
			legacyTitles = append(legacyTitles, row.Title)
		}
	}
	if len(legacyTitles) != 1 || legacyTitles[0] != "New" {
		t.Fatalf("legacy rows = %v", legacyTitles)
	}
}

// Rows written before conversations were the key may hold the same
// conversation twice; reading them keeps only the newest.
func TestDuplicateConversationTitleRowsKeepTheNewest(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	older := ownrecords.Seconds(float64(now.Add(-2 * time.Hour).Unix()))
	newer := ownrecords.Seconds(float64(now.Add(-time.Hour).Unix()))
	conv := "conv-a"
	rows := []ownrecords.SessionTitle{
		{Title: "newer", TerminalID: "%2", SessionID: &conv, UpdatedAt: &newer},
		{Title: "older", TerminalID: "%1", SessionID: &conv, UpdatedAt: &older},
		{Title: "legacy", TerminalID: "%3", UpdatedAt: &older},
	}
	raw, _ := json.Marshal(rows)
	v := nextconfig.Values{Exists: true, Raw: map[string]json.RawMessage{sessionTitlesKey: raw}}
	got := ownSessionTitles(v, now)
	if len(got) != 2 || got[0].Title != "legacy" || got[1].Title != "newer" {
		t.Fatalf("rows = %+v", got)
	}
}

func TestSmartTitleRefusesUnreadableHistoryBeforeSpending(t *testing.T) {
	item := session.Session{ID: "%49", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "conversation-49", State: session.StateIdle}
	s, router := serviceForTitle(t, item)
	s.firstSessionRequest = func(session.Session) (string, error) { return "", errors.New("history unavailable") }
	s.nameSession = func(context.Context, string, string) (string, error) {
		t.Fatal("unreadable history spent a naming turn")
		return "", nil
	}
	rec := router.title("smart-title", item.ID, "unreadable-title", `{}`)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "conversation_unreadable" {
		t.Fatalf("unreadable: %d %s", rec.Code, rec.Body)
	}
}

func TestSmartTitleUsesSessionAssistant(t *testing.T) {
	for _, tc := range []struct {
		assistant session.Assistant
		config    string
		wantNamer string
	}{
		{session.AssistantClaude, "session", "claude"},
		{session.AssistantCodex, "session", "codex"},
		{session.AssistantAntigravity, "session", "antigravity"},
		{session.AssistantAntigravity, "", "antigravity"},
		{session.AssistantClaude, "", "claude"},
		{session.AssistantCodex, "", "codex"},
		{session.AssistantClaude, "antigravity", "antigravity"},
	} {
		t.Run(string(tc.assistant)+"/config="+tc.config, func(t *testing.T) {
			item := session.Session{ID: "%99", Backend: session.BackendTmux, Assistant: tc.assistant,
				ConversationID: "conversation-99", State: session.StateIdle}
			s, router := serviceForTitle(t, item)
			if tc.config != "" {
				if _, err := nextconfig.Open(s.dir).Set(map[string]any{"auto_name_assistant": tc.config}); err != nil {
					t.Fatal(err)
				}
			}
			s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
			s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
			namedWith := ""
			s.nameSession = func(_ context.Context, _ string, assistant string) (string, error) {
				namedWith = assistant
				return "Test title", nil
			}
			rec := router.title("smart-title", item.ID, "smart-session-namer", `{}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("response code = %d %s", rec.Code, rec.Body)
			}
			if namedWith != tc.wantNamer {
				t.Fatalf("named with %q, want %q", namedWith, tc.wantNamer)
			}
			var reply contract.SessionTitleReply
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if string(reply.NamedBy) != tc.wantNamer {
				t.Fatalf("NamedBy = %q, want %q", reply.NamedBy, tc.wantNamer)
			}
		})
	}
}

func TestSmartTitleTreatsMissingOwnedHostAsUnreadable(t *testing.T) {
	item := session.Session{ID: "owned:acp:lost", Backend: session.BackendOwned, Binding: session.BindingProtocol,
		Assistant: session.AssistantAntigravity, ConversationID: "known-conversation"}
	s, router := serviceForTitle(t, item)
	s.nameSession = func(context.Context, string, string) (string, error) {
		t.Fatal("missing host spent a naming turn")
		return "", nil
	}
	rec := router.title("smart-title", item.ID, "missing-owned", `{}`)
	if rec.Code != http.StatusConflict || codeOf(t, rec) != "conversation_unreadable" {
		t.Fatalf("missing host: %d %s", rec.Code, rec.Body)
	}
}
