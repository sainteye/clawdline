package projectassistant

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCollaborationRequestPolicyAndReplyBoundary(t *testing.T) {
	q := BotMessageRequest{IdempotencyKey: "review", TargetBotID: "b", Text: strings.Repeat("a", MaxCollaborationRequestBytes)}
	if err := CheckCollaborationRequest(q, UserOrigin, 0); err != nil {
		t.Fatal(err)
	}
	q.Text += "a"
	if Code(CheckCollaborationRequest(q, UserOrigin, 0)) != CapacityFull {
		t.Fatal("request overflow accepted")
	}
	q.Text = "Review"
	if Code(CheckCollaborationRequest(q, NetworkRequestOrigin, 0)) != ScopeDenied {
		t.Fatal("network request allowed to make a local request")
	}
	for _, origin := range []TurnOrigin{BotRequestOrigin, BotReplyOrigin} {
		if err := CheckCollaborationRequest(q, origin, MaxCollaborationHops-1); err != nil {
			t.Fatalf("%s below hop limit: %v", origin, err)
		}
		if Code(CheckCollaborationRequest(q, origin, MaxCollaborationHops)) != CapacityFull {
			t.Fatalf("%s accepted a message at the hop limit", origin)
		}
	}
	whole := strings.Repeat("a", MaxCollaborationReplyBytes)
	if CollaborationReply(whole) != whole || ReplyTruncated(whole) {
		t.Fatal("a reply at the bound was changed")
	}
	long := strings.Repeat("界", MaxCollaborationReplyBytes)
	s := CollaborationReply(long)
	if !utf8.ValidString(s) || len(s) > MaxCollaborationReplyBytes || !ReplyTruncated(s) ||
		!strings.Contains(s, "original "+strconv.Itoa(len(long))+" bytes") || !strings.HasPrefix(long, s[:strings.Index(s, "\n\n"+ReplyTruncatedMarker)]) {
		t.Fatalf("invalid reply boundary: %d bytes, tail %q", len(s), s[len(s)-120:])
	}
	raw, _ := json.Marshal(Turn{})
	for _, key := range []string{`"origin"`, `"exchange_id"`, `"hops"`} {
		if strings.Contains(string(raw), key) {
			t.Fatal("empty legacy canonical shape changed", string(raw))
		}
	}
	if ValidateTurnOrigin(Turn{Origin: UserOrigin, ExchangeID: "forged"}) == nil {
		t.Fatal("user acquired exchange authority")
	}
}

func TestBotRequestTitle(t *testing.T) {
	for _, tc := range []struct {
		title, text, want string
	}{
		{"Audit the upload queue", "Start from the newest report。Then check older reports.", "Audit the upload queue"},
		{"", "  核對手機排版。然後回報。", "核對手機排版"},
		{"", "檢查部署！追蹤結果", "檢查部署"},
		{"", "Inspect the deck? Then report", "Inspect the deck"},
		{"", "Check the queue. Report the count", "Check the queue"},
		{"", "  檢查執行緒  \r\n附上畫面", "檢查執行緒"},
		{"", "?! \nFirst task!", "First task"},
		{"", "？", "？"},
		{"", strings.Repeat("查", MaxNameRunes), strings.Repeat("查", MaxNameRunes)},
		{"", strings.Repeat("查", MaxNameRunes+1) + "。Next", strings.Repeat("查", MaxNameRunes-1) + "…"},
	} {
		if got := BotRequestTitle(tc.title, tc.text); got != tc.want {
			t.Errorf("BotRequestTitle(%q, %q) = %q, want %q", tc.title, tc.text, got, tc.want)
		}
	}
}

func TestCollaborationRequestTitleIsOptionalAndBounded(t *testing.T) {
	for _, title := range []string{"", strings.Repeat("查", MaxNameRunes)} {
		q := BotMessageRequest{IdempotencyKey: "key", TargetBotID: "target", Text: "Review.", Title: title}
		if err := CheckCollaborationRequest(q, UserOrigin, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, title := range []string{" ", "two\nlines", strings.Repeat("查", MaxNameRunes+1)} {
		q := BotMessageRequest{IdempotencyKey: "key", TargetBotID: "target", Text: "Review.", Title: title}
		err := CheckCollaborationRequest(q, UserOrigin, 0)
		if refused, ok := err.(*Failure); !ok || refused.Code != Invalid || refused.Field != "bot_request_title" {
			t.Errorf("invalid title %q: %v", title, err)
		}
	}
}
