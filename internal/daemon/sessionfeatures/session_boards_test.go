package sessionfeatures

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	sb "github.com/sainteye/clawdline/internal/domain/sessionboard"
)

func boardFixture(t *testing.T) (*Service, *session.Session) {
	t.Helper()
	dir := t.TempDir()
	row := &session.Session{ID: "owned:acp:board", Backend: session.BackendOwned, Binding: session.BindingProtocol,
		Assistant: session.AssistantAntigravity, CWD: dir, ConversationID: "board-conversation", State: session.StateIdle}
	row.Observation.Freshness = session.FreshnessCurrent
	s, _ := testService(t)
	s.runtime.FreshReading = func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{*row}, Complete: true}
	}
	s.runtime.HasProject = func(context.Context, string) bool { return true }
	return s, row
}

func TestSessionBoardRefusesTheNextConversationOnTheSameTerminal(t *testing.T) {
	s, row := boardFixture(t)
	router := mountFeatureRouter(t, s)
	scope, _ := projects.ResolveScope(row.CWD)
	project := scope.ID
	old := row.ConversationID
	if _, _, ok := s.sessionBoardActor(t.Context(), s.runtime.FreshReading(t.Context()), old, false); !ok {
		t.Fatal("test Session identity did not resolve")
	}
	call := func(conversation, action, board string, want int) *httptest.ResponseRecorder {
		t.Helper()
		path := sessionBoardRoute + "?conversation_id=" + url.QueryEscape(conversation)
		method, key := http.MethodPost, "test-key"
		if action == "" {
			method, key = http.MethodGet, ""
			path += "&board=" + board
		}
		rec := router.call(method, path, action, key, router.machine)
		if rec.Code != want {
			t.Fatalf("%s: got %d, want %d, response %s", action, rec.Code, want, rec.Body)
		}
		return rec
	}

	rec := call(old, `{"action":"create","name":"Acceptance","text":"Compare one build"}`, "", http.StatusOK)
	var created sb.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("create receipt: %s (%v)", rec.Body, err)
	}
	rec = call(old, "", created.ID, http.StatusOK)
	var page sb.Page
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Board.Project != project || len(page.Board.Members) != 1 {
		t.Fatalf("board page: %s (%v)", rec.Body, err)
	}
	inboxQuery := sessionBoardInboxRoute + "?board=" + created.ID + "&conversation_id=" + url.QueryEscape(old)
	readInbox := func(path string, status int) {
		t.Helper()
		got := router.call(http.MethodGet, path, "", "", router.machine)
		if got.Code != status {
			t.Fatalf("native inbox status = %d, want %d: %s", got.Code, status, got.Body)
		}
	}
	readInbox(inboxQuery, http.StatusOK)
	readInbox(inboxQuery+"&member=codex:other", http.StatusForbidden)
	readInbox(inboxQuery+"&after=1&before=2", http.StatusBadRequest)
	row.ConversationID = "20000000-0000-4000-8000-000000000004"
	readInbox(inboxQuery, http.StatusForbidden)
	call(old, "", created.ID, http.StatusForbidden)
	call(row.ConversationID, "", created.ID, http.StatusForbidden)
	call(row.ConversationID, `{"action":"join","board":"`+created.ID+`"}`, "", http.StatusOK)
	call(row.ConversationID, "", created.ID, http.StatusOK)
	call(row.ConversationID, `{"action":"archive","board":"`+created.ID+`"}`, "", http.StatusForbidden)

	rec = router.call(http.MethodGet, sessionBoardRoute+"?conversation_id="+row.ConversationID, "", "", router.local)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("paired person selected a Session actor: %d %s", rec.Code, rec.Body)
	}
}

func TestPersonCanAddLiveSessionsToBoardWithoutActingAsThem(t *testing.T) {
	s, row := boardFixture(t)
	router := mountFeatureRouter(t, s)
	lead := string(row.Assistant) + ":" + row.ConversationID
	request := func(status int, method, path, body, key, token string) *httptest.ResponseRecorder {
		t.Helper()
		rec := router.call(method, path, body, key, token)
		if rec.Code != status {
			t.Fatalf("got %d, want %d: %s", rec.Code, status, rec.Body)
		}
		return rec
	}
	command := func(value sb.Command) string {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	create := sb.Command{Action: "create", Name: "Acceptance", Text: "Compare one build", Target: lead, Members: []string{lead}}
	rec := request(http.StatusOK, http.MethodPost, sessionBoardRoute, command(create), "create-voice-board", router.local)
	var result sb.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatalf("create receipt: %s (%v)", rec.Body, err)
	}
	row.ConversationID = "20000000-0000-4000-8000-000000000005"
	member := string(row.Assistant) + ":" + row.ConversationID
	add := sb.Command{Action: "add-members", Board: result.ID, Members: []string{member}}
	request(http.StatusForbidden, http.MethodPost, sessionBoardRoute+"?conversation_id="+url.QueryEscape(row.ConversationID),
		command(add), "", router.machine)
	add.Members = append(add.Members, "codex:unavailable")
	request(http.StatusForbidden, http.MethodPost, sessionBoardRoute, command(add), "", router.local)
	request(http.StatusForbidden, http.MethodGet, sessionBoardRoute+"?conversation_id="+url.QueryEscape(row.ConversationID)+"&board="+result.ID,
		"", "", router.machine)
	add.Members = add.Members[:1]
	for range 2 {
		request(http.StatusOK, http.MethodPost, sessionBoardRoute, command(add), "", router.local)
	}
	rec = request(http.StatusOK, http.MethodGet, sessionBoardRoute+"?conversation_id="+url.QueryEscape(row.ConversationID)+"&board="+result.ID,
		"", "", router.machine)
	var page sb.Page
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Board.Members) != 2 || page.Board.Lead != lead {
		t.Fatalf("member page: %s (%v)", rec.Body, err)
	}
}

func TestSessionBoardRosterDistinguishesMembershipFromTheSessionList(t *testing.T) {
	s, row := boardFixture(t)
	router := mountFeatureRouter(t, s)
	ctx := t.Context()
	scope, _ := projects.ResolveScope(row.CWD)
	project := scope.ID
	lead := sb.Actor{ID: "claude:present", Label: "Lead"}
	away := sb.Actor{ID: "claude:away", Label: "Away"}
	stale := sb.Actor{ID: "claude:stale", Label: "Stale"}
	left := sb.Actor{ID: "claude:left", Label: "Left"}
	change := func(actor sb.Actor, cmd sb.Command) sb.Result {
		t.Helper()
		result, err := sessionstore.NewBoard(s.runtime.Store.DB()).ChangeSessionBoard(ctx, project, actor, sb.Actor{}, cmd, "setup", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	board := change(lead, sb.Command{Action: "create", Name: "Review", Text: "Coordinate review"}).ID
	for _, member := range []sb.Actor{away, stale, left} {
		change(member, sb.Command{Action: "join", Board: board})
	}
	change(left, sb.Command{Action: "leave", Board: board})

	snapshot := daemonports.SessionFeatureList{}
	rows := []daemonports.SessionFeatureListRow{
		{Assistant: "claude", ConversationID: "present", Current: true},
		{Assistant: "claude", ConversationID: "stale"},
		{Assistant: "claude", ConversationID: "left", Current: true},
	}
	s.runtime.SessionList = func() daemonports.SessionFeatureList {
		snapshot.Rows, snapshot.Count = slices.Values(rows), len(rows)
		return snapshot
	}
	type memberWire struct {
		ID       string `json:"id"`
		Presence string `json:"presence"`
	}
	type boardWire struct {
		Members []memberWire `json:"members"`
	}
	check := func(query string, wantAway string) {
		t.Helper()
		rec := router.call(http.MethodGet, sessionBoardRoute+query, "", "", router.local)
		var result struct {
			Board  boardWire   `json:"board"`
			Boards []boardWire `json:"boards"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("roster status %d: %s (%v)", rec.Code, rec.Body, err)
		}
		members := result.Board.Members
		if len(result.Boards) == 1 {
			members = result.Boards[0].Members
		}
		got := map[string]string{}
		for _, member := range members {
			got[member.ID] = member.Presence
		}
		if len(got) != 3 || got[lead.ID] != "listed" || got[away.ID] != wantAway || got[stale.ID] != "" {
			t.Fatalf("roster from %s: %+v", query, got)
		}
		if _, found := got[left.ID]; found {
			t.Fatal("a Session that left the board is still enrolled")
		}
	}
	check("", "")
	snapshot.CloudComplete = true
	check("?board="+board, "not_listed")
	rows = append(rows, daemonports.SessionFeatureListRow{
		Assistant: "claude", Identity: contract.IdentityBindingNoRecord, Current: true,
	})
	check("?board="+board, "not_listed")
	rows[len(rows)-1].Identity = contract.IdentityBindingUnreadable
	check("?board="+board, "")
}

func TestSessionBoardArchivesOnlyAfterTwoCompleteReadingsWithoutListedMembers(t *testing.T) {
	s, row := boardFixture(t)
	ctx := t.Context()
	scope, _ := projects.ResolveScope(row.CWD)
	project := scope.ID
	lead := sb.Actor{ID: "claude:lead", Label: "Lead"}
	now := time.Now()
	created, err := sessionstore.NewBoard(s.runtime.Store.DB()).ChangeSessionBoard(ctx, project, lead, sb.Actor{},
		sb.Command{Action: "create", Name: "Review", Text: "Historical work"}, "setup", now)
	if err != nil {
		t.Fatal(err)
	}
	var previous map[string]sb.Board
	check := func(wire daemonports.SessionFeatureList, wantArchived bool) {
		t.Helper()
		boards, err := sessionstore.NewBoard(s.runtime.Store.DB()).SessionBoards(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		previous, err = s.archiveInactiveSessionBoards(ctx, previous, boards, wire, now)
		if err != nil {
			t.Fatal(err)
		}
		page, err := sessionstore.NewBoard(s.runtime.Store.DB()).SessionBoardPage(ctx, "", "", created.ID, 0, 0)
		if err != nil || (page.Board.ArchivedAt != 0) != wantArchived {
			t.Fatalf("archived_at = %d, want archived %t, error %v", page.Board.ArchivedAt, wantArchived, err)
		}
	}
	empty := daemonports.SessionFeatureList{Complete: true, CloudComplete: true}
	presentRows := []daemonports.SessionFeatureListRow{{ConversationID: "lead", Assistant: "claude", Current: true}}
	present := daemonports.SessionFeatureList{Complete: true, CloudComplete: true, Rows: slices.Values(presentRows), Count: len(presentRows)}
	check(present, false)
	check(present, false)
	check(empty, false)
	check(daemonports.SessionFeatureList{}, false)
	check(empty, false)
	check(daemonports.SessionFeatureList{CloudComplete: true}, false)
	check(empty, false)
	unknown := present
	presentRows[0].ConversationID = ""
	presentRows[0].Identity = contract.IdentityBindingUnreadable
	check(unknown, false)
	check(empty, false)
	check(empty, true)
}

func TestSessionBoardNamesReuseThePublishedListForEveryPost(t *testing.T) {
	s := &Service{}
	const id = "known-conversation"
	rows := []daemonports.SessionFeatureListRow{
		{TerminalID: "first", Assistant: "codex", ConversationID: id, Label: "Current title", Current: true},
	}
	publishedReads := 0
	s.runtime.PublishedList = func() daemonports.SessionFeatureList {
		publishedReads++
		return daemonports.SessionFeatureList{Rows: slices.Values(rows), Count: len(rows)}
	}
	actor := sb.Actor{ID: "codex:" + id, Label: "Saved title"}
	boards := []sb.Board{{Members: []sb.Actor{actor}}}
	posts := make([]sb.Post, sb.MaxPosts)
	for i := range posts {
		posts[i].Author = actor
	}
	s.projectSessionBoardNames(false, boards, posts)
	if got := boards[0].Members[0].Label; got != "Current title" {
		t.Fatalf("roster title: %q", got)
	}
	for _, post := range posts {
		if post.Author.Label != "Current title" {
			t.Fatalf("author title: %q", post.Author.Label)
		}
	}
	if publishedReads != 1 {
		t.Fatalf("projecting %d posts read the published list %d times", len(posts), publishedReads)
	}
	second := rows[0]
	second.TerminalID, second.Label = "second", "Duplicate title"
	rows = append(rows, second)
	boards[0].Members[0], posts[0].Author = actor, actor
	s.projectSessionBoardNames(false, boards, posts[:1])
	if boards[0].Members[0] != actor || posts[0].Author != actor {
		t.Fatal("ambiguous identity replaced a saved title")
	}
}
