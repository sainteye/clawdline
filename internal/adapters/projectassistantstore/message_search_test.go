package projectassistantstore

import (
	"fmt"
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var searchBase = time.Date(2026, 11, 27, 12, 0, 0, 0, time.FixedZone("TPE", 8*3600))

// writeSearchMessages stores messages in a Bot's current conversation through
// the ordinary persist path, which is what the triggers follow.
func writeSearchMessages(t *testing.T, s *Store, key pa.BotKey, change func(*aggregate), msgs ...pa.Message) {
	t.Helper()
	tx, err := s.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a, err := load(testContext, tx, key)
	if err != nil {
		t.Fatal(err)
	}
	f := pa.Fence{Key: key, Project: a.Bot.Project, ConversationID: a.Bot.ConversationID}
	for _, m := range msgs {
		if m.Fence.ConversationID == "" {
			m.Fence = f
		}
		replaced := false
		for i := range a.Messages {
			if a.Messages[i].ID == m.ID {
				a.Messages[i], replaced = m, true
			}
		}
		if !replaced {
			a.Messages = append(a.Messages, m)
		}
	}
	if change != nil {
		change(&a)
	}
	expected := a.Bot.Version
	a.Bot.Version++
	if err = persist(testContext, tx, a, expected); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func searchMessage(id string, seq int64, kind pa.MessageKind, text string) pa.Message {
	return pa.Message{ID: id, Seq: seq, TurnID: "turn-" + id, Kind: kind, Text: text, At: searchBase.Add(time.Duration(seq) * time.Minute)}
}

func searchFor(t *testing.T, s *Store, bot, query string) pa.MessageSearchResult {
	t.Helper()
	got, err := s.SearchMessages(testContext, pa.MessageSearchQuery{MachineID: "machine", BotID: bot, Query: query})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func hitIDs(r pa.MessageSearchResult) string {
	var out []string
	for _, b := range r.Bots {
		for _, h := range b.Hits {
			out = append(out, b.Key.BotID+":"+h.MessageID)
		}
	}
	return strings.Join(out, ",")
}

func TestMessageSearchFindsOnlyWhatThePersonAndBotsSaid(t *testing.T) {
	_, s, _ := testDB(t)
	a := seed(t, s, "a")
	notice := searchMessage("notice", 3, pa.NoticeMessage, "部署 report from Clawdline")
	work := searchMessage("work", 4, pa.WorkMessage, "部署 work report")
	output := searchMessage("output", 5, pa.AssistantMessage, "部署 artifact")
	output.Output = &pa.Output{ID: "out"}
	writeSearchMessages(t, s, a.Key, nil,
		searchMessage("user", 1, pa.UserMessage, "請把 console 部署到正式環境"),
		searchMessage("reply", 2, pa.AssistantMessage, "Cloud console 已**部署**，BUILD.json 對上"),
		notice, work, output)

	got := searchFor(t, s, "", "部署")
	if ids := hitIDs(got); ids != "a:reply,a:user" {
		t.Fatalf("two-character Chinese word matched %q, want the reply and the person's message only", ids)
	}
	if got.Bots[0].Count != 2 || got.Truncated {
		t.Fatalf("count %d truncated %v", got.Bots[0].Count, got.Truncated)
	}
	if snippet := got.Bots[0].Hits[0].Snippet; snippet != "Cloud console 已部署，BUILD.json 對上" {
		t.Fatalf("snippet %q keeps Markdown marks", snippet)
	}
	if ids := hitIDs(searchFor(t, s, "", "BUILD.JSON")); ids != "a:reply" {
		t.Fatalf("ASCII case folding matched %q", ids)
	}
	if ids := hitIDs(searchFor(t, s, "", "console 正式")); ids != "a:user" {
		t.Fatalf("every word must occur; matched %q", ids)
	}
}

func TestMessageSearchKeepsToListedBotsAndCurrentConversations(t *testing.T) {
	_, s, _ := testDB(t)
	visible, hidden, worker := seed(t, s, "visible"), seed(t, s, "hidden"), seed(t, s, "worker")
	old := searchMessage("old", 1, pa.UserMessage, "deploy from an earlier conversation")
	old.Fence = pa.Fence{Key: visible.Key, Project: visible.Project, ConversationID: "chat/earlier"}
	writeSearchMessages(t, s, visible.Key, nil, old, searchMessage("now", 2, pa.UserMessage, "deploy now"))
	writeSearchMessages(t, s, hidden.Key, func(a *aggregate) { a.Bot.Hidden = true }, searchMessage("h", 1, pa.UserMessage, "deploy hidden"))
	owner := visible.Key
	writeSearchMessages(t, s, worker.Key, func(a *aggregate) { a.BackgroundOwner = &owner }, searchMessage("w", 1, pa.UserMessage, "deploy brief"))

	if ids := hitIDs(searchFor(t, s, "", "deploy")); ids != "visible:now" {
		t.Fatalf("matched %q; hidden Bots, background workers and earlier conversations are not listed", ids)
	}
	if _, err := s.SearchMessages(testContext, pa.MessageSearchQuery{MachineID: "machine", BotID: "hidden", Query: "deploy"}); pa.Code(err) != pa.NotFound {
		t.Fatalf("a hidden Bot's own search answered %v", err)
	}
}

func TestMessageSearchOrdersNewestFirstAndBoundsEachBot(t *testing.T) {
	_, s, _ := testDB(t)
	early, late := seed(t, s, "early"), seed(t, s, "late")
	var msgs []pa.Message
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, searchMessage(fmt.Sprintf("e%d", i), int64(i), pa.AssistantMessage, "release notes"))
	}
	writeSearchMessages(t, s, early.Key, nil, msgs...)
	writeSearchMessages(t, s, late.Key, nil, searchMessage("l1", 30, pa.UserMessage, "release today?"))

	got := searchFor(t, s, "", "release")
	if ids := hitIDs(got); ids != "late:l1,early:e5,early:e4,early:e3" {
		t.Fatalf("got %q, want the newest Bot first and %d hits per Bot", ids, pa.MaxMessageSearchBotHits)
	}
	if got.Bots[1].Count != 5 {
		t.Fatalf("the earlier Bot counted %d matches, want 5", got.Bots[1].Count)
	}
	one := searchFor(t, s, "early", "release")
	if len(one.Bots) != 1 || len(one.Bots[0].Hits) != 5 {
		t.Fatalf("a search in one conversation returns every match to step through: %q", hitIDs(one))
	}
}

func TestMessageSearchFollowsEditsDeletionAndBackfill(t *testing.T) {
	db, s, _ := testDB(t)
	b := seed(t, s, "b")
	writeSearchMessages(t, s, b.Key, nil, searchMessage("q", 1, pa.UserMessage, "draft about invoices"))
	writeSearchMessages(t, s, b.Key, nil, searchMessage("q", 1, pa.UserMessage, "draft about receipts"))
	if ids := hitIDs(searchFor(t, s, "", "invoices")); ids != "" {
		t.Fatalf("an edited message still matched its old text: %q", ids)
	}
	if ids := hitIDs(searchFor(t, s, "", "receipts")); ids != "b:q" {
		t.Fatalf("an edited message did not match its new text: %q", ids)
	}

	// A database from before this table copies its messages once.
	for _, statement := range []string{`DROP TRIGGER project_assistant_message_search_insert`, `DROP TRIGGER project_assistant_message_search_update`,
		`DROP TRIGGER project_assistant_message_search_delete`, `DROP TABLE project_assistant_message_search`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Installer{}).Install(testContext, db); err != nil {
		t.Fatal(err)
	}
	if ids := hitIDs(searchFor(t, s, "", "receipts")); ids != "b:q" {
		t.Fatalf("backfill found %q", ids)
	}

	tx, err := s.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = deleteBotFacts(testContext, tx, b.Key); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM project_assistant_message_search`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a deleted Bot left %d search rows (%v)", n, err)
	}
}

func TestMessageSearchRefusesNoiseQueries(t *testing.T) {
	_, s, _ := testDB(t)
	seed(t, s, "a")
	for _, q := range []string{"", " ", "部", "a", "one two three four five", strings.Repeat("x", pa.MaxMessageSearchQueryBytes+1), "bad\x00query"} {
		if _, err := s.SearchMessages(testContext, pa.MessageSearchQuery{MachineID: "machine", Query: q}); pa.Code(err) != pa.Invalid {
			t.Fatalf("query %q answered %v, want invalid", q, err)
		}
	}
}

func TestMessageSearchLeavesOutWhatTheChatDoesNotShow(t *testing.T) {
	_, s, _ := testDB(t)
	a := seed(t, s, "a")
	writeSearchMessages(t, s, a.Key, nil,
		searchMessage("own", 1, pa.UserMessage, "deploy in the Bot's own chat"),
		searchMessage("room", 2, pa.AssistantMessage, "deploy said in a group room"),
		searchMessage("queued", 3, pa.UserMessage, "deploy queued and then withdrawn"))
	if ids := hitIDs(searchFor(t, s, "", "deploy")); ids != "a:queued,a:room,a:own" {
		t.Fatalf("before the turns change: %q", ids)
	}
	// The turns change after their messages were written, which no message
	// trigger sees: a room turn and a queued turn the person withdrew.
	writeSearchMessages(t, s, a.Key, func(g *aggregate) {
		f := pa.Fence{Key: a.Key, Project: g.Bot.Project, ConversationID: g.Bot.ConversationID}
		g.Turns["turn-room"] = pa.Turn{ID: "turn-room", Fence: f, MessageID: "room", State: pa.TurnSucceeded, Room: &pa.RoomTicket{Group: pa.BotKey{MachineID: "machine", BotID: "group"}, Member: a.Key}}
		g.Turns["turn-queued"] = pa.Turn{ID: "turn-queued", Fence: f, MessageID: "queued", State: pa.TurnCancelled}
	})
	if ids := hitIDs(searchFor(t, s, "", "deploy")); ids != "a:own" {
		t.Fatalf("matched %q; a group room's turn and a withdrawn queued turn are not in the Bot's chat", ids)
	}
}
