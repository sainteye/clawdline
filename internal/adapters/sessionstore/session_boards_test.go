package sessionstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	sb "github.com/sainteye/clawdline/internal/domain/sessionboard"
)

func TestSessionBoardLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead", Persona: "architect"}
	member := sb.Actor{ID: "claude:member", Label: "Member", Persona: "code-reviewer"}
	person := sb.Actor{Label: "Person"}
	now := time.Now()
	const project = "project-one"
	change := func(actor, target sb.Actor, cmd sb.Command, key string, want error) sb.Result {
		t.Helper()
		got, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, actor, target, cmd, key, now)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", cmd.Action, err, want)
		}
		return got
	}
	create := sb.Command{Action: "create", Name: "Acceptance", Text: "Share one build"}
	id := change(lead, sb.Actor{}, create, "create", nil).ID
	if got := change(lead, sb.Actor{}, create, "create", nil); got.ID != id {
		t.Fatal("replayed create returned a different board")
	}
	create.Text = "A different purpose"
	change(lead, sb.Actor{}, create, "create", sb.ErrReplay)
	post := sb.Command{Action: "post", Board: id, Text: "Pinned build"}
	change(member, sb.Actor{}, post, "post", sb.ErrDenied)
	change(lead, sb.Actor{}, post, "lead-post", nil)
	list, err := sessionstore.NewBoard(st.DB()).SessionBoards(ctx, project, member.ID)
	if err != nil || len(list) != 1 || len(list[0].Members) != 0 || list[0].Purpose == "" || list[0].Latest != 0 {
		t.Fatalf("discovery returned %v, %v", list, err)
	}
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, project, member.ID, id, 0, 0); !errors.Is(err, sb.ErrDenied) {
		t.Fatal(err)
	}
	// Cross-project join succeeds; another Session can join boards across Projects.
	if _, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "other", member, sb.Actor{}, sb.Command{Action: "join", Board: id}, "", now); err != nil {
		t.Fatal(err)
	}
	change(member, sb.Actor{}, sb.Command{Action: "summary", Board: id, Text: "Summary"}, "", sb.ErrDenied)
	change(lead, sb.Actor{}, sb.Command{Action: "summary", Board: id, Text: "Summary"}, "", nil)
	post.ReplyTo = 1
	post.Text = "Reply"
	if got := change(member, sb.Actor{}, post, "post", nil); got.Seq != 2 {
		t.Fatal(got)
	}
	if got := change(member, sb.Actor{}, post, "post", nil); got.Seq != 2 {
		t.Fatal(got)
	}
	change(lead, member, sb.Command{Action: "transfer", Board: id, Target: member.ID}, "", nil)
	change(lead, sb.Actor{}, sb.Command{Action: "leave", Board: id}, "", nil)
	change(lead, sb.Actor{}, sb.Command{Action: "archive", Board: id}, "", sb.ErrDenied)
	change(member, sb.Actor{}, sb.Command{Action: "archive", Board: id}, "", nil)
	change(member, sb.Actor{}, post, "new-post", sb.ErrClosed)
	if got := change(member, sb.Actor{}, post, "post", nil); got.Seq != 2 {
		t.Fatal(got)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, project, member.ID, id, 1, 0)
	if err != nil || page.Board.ArchivedAt == 0 || page.Board.Lead != member.ID ||
		page.Board.Summary != "Summary" || len(page.Board.Members) != 1 || page.Board.Members[0] != member ||
		len(page.Posts) != 1 || page.Posts[0].ReplyTo != 1 || page.Posts[0].Author != member {
		t.Fatalf("reopened board: %+v %v", page, err)
	}
	if err := sessionstore.NewBoard(st.DB()).PruneSessionBoards(ctx, now.AddDate(0, 0, sb.MaxArchiveDays-1)); err != nil {
		t.Fatal(err)
	}
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", person.ID, id, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := sessionstore.NewBoard(st.DB()).PruneSessionBoards(ctx, now.AddDate(0, 0, sb.MaxArchiveDays)); err != nil {
		t.Fatal(err)
	}
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", person.ID, id, 0, 0); !errors.Is(err, sb.ErrMissing) {
		t.Fatal(err)
	}
	if n, err := sessionstore.NewBoard(st.DB()).SessionBoardOccupancy(ctx, "members"); n != 0 || err != nil {
		t.Fatalf("archive cleanup left %d members: %v", n, err)
	}
}

func TestSessionBoardAddsRolesToAnExistingStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	now := time.Now()
	board, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", lead, sb.Actor{}, sb.Command{Action: "create", Name: "Review", Text: "Share decisions"}, "create", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"session_board_members", "session_board_posts"} {
		if _, err := st.DB().Writer().Exec("ALTER TABLE " + table + " DROP COLUMN persona"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id := board.ID
	lead.Persona = "architect"
	if _, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", lead, sb.Actor{}, sb.Command{Action: "join", Board: id}, "", now); err != nil {
		t.Fatal(err)
	}
	page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "project", lead.ID, id, 0, 0)
	if err != nil || len(page.Board.Members) != 1 || page.Board.Members[0] != lead {
		t.Fatalf("migrated board: %+v %v", page, err)
	}
}

func TestSessionBoardMigratesReplyRecipients(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	now := time.Now()
	change := func(actor sb.Actor, cmd sb.Command, key string) sb.Result {
		t.Helper()
		out, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", actor, sb.Actor{}, cmd, key, now)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	board := change(lead, sb.Command{Action: "create", Name: "Review", Text: "Topic"}, "create").ID
	original := change(lead, sb.Command{Action: "post", Board: board, Text: "Original"}, "original")
	reply := change(sb.Actor{}, sb.Command{Action: "post", Board: board, Text: "Reply", ReplyTo: original.Seq}, "reply")
	if _, err := st.DB().Writer().Exec("ALTER TABLE session_board_posts DROP COLUMN reply_actor"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Writer().Exec("DELETE FROM session_board_posts WHERE board=? AND seq=?", board, original.Seq); err != nil {
		t.Fatal(err)
	}
	inbox, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, "project", lead.ID, board, 0, 0)
	if err != nil || len(inbox.Posts) != 1 || inbox.Posts[0].Seq != reply.Seq {
		t.Fatalf("migrated inbox: %+v, %v", inbox, err)
	}
}

func TestSessionBoardConcurrentPostAndArchive(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	now := time.Now()
	b, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", lead, sb.Actor{}, sb.Command{Action: "create", Name: "Room", Text: "Purpose"}, "create", now)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	errs := make(chan error, 3)
	post := sb.Command{Action: "post", Board: b.ID, Text: "Only saved once"}
	for _, c := range []sb.Command{post, post, {Action: "archive", Board: b.ID}} {
		group.Go(func() {
			_, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", lead, sb.Actor{}, c, "same-key", now)
			errs <- err
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, sb.ErrClosed) {
			t.Fatal(err)
		}
	}
	page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "project", lead.ID, b.ID, 0, 0)
	if err != nil || page.Board.ArchivedAt == 0 || len(page.Posts) > 1 || page.Board.Latest != int64(len(page.Posts)) {
		t.Fatalf("archive raced with post: %+v %v", page, err)
	}
	if _, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", lead, sb.Actor{}, post, "new-key", now); !errors.Is(err, sb.ErrClosed) {
		t.Fatal(err)
	}
}

func TestSessionBoardRetainsOnlyNewestPostsAndKeepsCounting(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const project = "project"
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	member := sb.Actor{ID: "claude:member", Label: "Member"}
	now := time.Now()
	change := func(actor sb.Actor, cmd sb.Command, key string, want error) sb.Result {
		t.Helper()
		result, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, actor, sb.Actor{}, cmd, key, now)
		if !errors.Is(err, want) {
			t.Fatalf("change %q (%s): got %v, want %v", key, cmd.Action, err, want)
		}
		return result
	}
	board := change(lead, sb.Command{Action: "create", Name: "Review", Text: "Topic"}, "create", nil).ID
	change(member, sb.Command{Action: "join", Board: board}, "", nil)
	post := sb.Command{Action: "post", Board: board, Text: "Discussion"}
	for seq := int64(1); seq <= sb.MaxPosts; seq++ {
		if got := change(lead, post, fmt.Sprint(seq), nil).Seq; got != seq {
			t.Fatalf("first window sequence = %d, want %d", got, seq)
		}
	}
	reply := sb.Command{Action: "post", Board: board, Text: "Reply while the oldest post is still visible", ReplyTo: 1}
	replySeq := change(member, reply, "reply", nil).Seq
	if replySeq != sb.MaxPosts+1 {
		t.Fatalf("first new sequence = %d", replySeq)
	}
	if got := change(member, reply, "reply", nil).Seq; got != replySeq {
		t.Fatalf("retry after original was removed = %d, want %d", got, replySeq)
	}
	reply.Text = "Changed retry"
	change(member, reply, "reply", sb.ErrReplay)
	change(member, reply, "late-reply", sb.ErrInvalid)
	change(lead, post, "1", sb.ErrPostExpired)

	var group sync.WaitGroup
	for _, key := range []string{"next-a", "next-b"} {
		group.Go(func() {
			if _, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, lead, sb.Actor{}, post, key, now); err != nil {
				t.Errorf("concurrent post %s: %v", key, err)
			}
		})
	}
	group.Wait()
	var seqs []int64
	cursor := int64(1) // An evicted post is still a valid pagination boundary.
	for {
		page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, project, lead.ID, board, cursor, 0)
		if err != nil || page.Board.Latest != replySeq+2 || (page.More && len(page.Posts) == 0) {
			t.Fatalf("thread after %d: %+v, %v", cursor, page, err)
		}
		for _, p := range page.Posts {
			seqs = append(seqs, p.Seq)
		}
		if !page.More {
			break
		}
		cursor = seqs[len(seqs)-1]
	}
	if len(seqs) != sb.MaxPosts {
		t.Fatalf("retained %d posts", len(seqs))
	}
	for i, seq := range seqs {
		if seq != int64(i+4) {
			t.Fatalf("retained post %d has sequence %d", i, seq)
		}
	}
	if n, err := sessionstore.NewBoard(st.DB()).SessionBoardOccupancy(ctx, "posts"); err != nil || n != sb.MaxPosts {
		t.Fatalf("retention occupancy = %d, %v", n, err)
	}
	inbox, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, project, lead.ID, board, sb.MaxPosts, 0)
	if err != nil || len(inbox.Posts) != 1 || inbox.Posts[0].Seq != replySeq || inbox.Posts[0].ReplyTo != 1 {
		t.Fatalf("retained reply to removed original: %+v, %v", inbox, err)
	}
}

func TestSessionBoardInboxPagesOnlyOtherAuthorsDirectReplies(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const project = "project"
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	member := sb.Actor{ID: "claude:member", Label: "Member"}
	person := sb.Actor{Label: "Person"}
	now := time.Now()
	change := func(actor, target sb.Actor, cmd sb.Command, key string) sb.Result {
		t.Helper()
		out, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, actor, target, cmd, key, now)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	post := func(actor sb.Actor, id string, replyTo int64, text string) int64 {
		return change(actor, sb.Actor{}, sb.Command{Action: "post", Board: id, Text: text, ReplyTo: replyTo}, text).Seq
	}
	other := change(lead, sb.Actor{}, sb.Command{Action: "create", Name: "Other", Text: "Other topic"}, "other").ID
	otherOriginal := post(lead, other, 0, "Other board original")
	board := change(lead, sb.Actor{}, sb.Command{Action: "create", Name: "Review", Text: "Topic"}, "create").ID
	change(member, sb.Actor{}, sb.Command{Action: "join", Board: board}, "")
	mine := post(lead, board, 0, "Mine")
	theirs := post(member, board, 0, "Theirs")
	post(lead, board, mine, "Self-reply")
	first := post(person, board, mine, "Person reply")
	post(person, board, theirs, "Someone else's reply")
	post(person, other, otherOriginal, "Other board reply")
	last := first
	for i := range sb.MaxPageRows {
		last = post(member, board, mine, fmt.Sprintf("Reply %d", i))
	}

	page, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, project, lead.ID, board, 0, 0)
	if err != nil || !page.More || len(page.Posts) != sb.MaxPageRows || page.Posts[len(page.Posts)-1].Seq != last {
		t.Fatalf("newest replies: %+v, %v", page, err)
	}
	for _, reply := range page.Posts {
		if reply.Author != member || reply.ReplyTo != mine {
			t.Fatalf("unrelated reply: %+v", reply)
		}
	}
	earlier, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, "", lead.ID, board, 0, page.Posts[0].Seq)
	if err != nil || earlier.More || len(earlier.Posts) != 1 || earlier.Posts[0].Seq != first || earlier.Posts[0].ReplyTo != mine {
		t.Fatalf("older replies: %+v, %v", earlier, err)
	}
	newer, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, project, lead.ID, board, first, 0)
	if err != nil || !slices.Equal(newer.Posts, page.Posts) || newer.More {
		t.Fatalf("newer replies: %+v, %v", newer, err)
	}
	if got, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, "another project", lead.ID, board, 0, 0); err != nil || !slices.Equal(got.Posts, page.Posts) {
		t.Fatalf("cross-project inbox: %+v, %v", got, err)
	}
	change(lead, member, sb.Command{Action: "transfer", Board: board, Target: member.ID}, "")
	change(lead, sb.Actor{}, sb.Command{Action: "leave", Board: board}, "")
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardInbox(ctx, project, lead.ID, board, 0, 0); !errors.Is(err, sb.ErrDenied) {
		t.Fatalf("left member still has an inbox: %v", err)
	}
}

func TestSessionBoardsShowRecentActivityBeforeArchives(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	now := time.Unix(1000, 0)
	change := func(actor sb.Actor, cmd sb.Command, key string, delta time.Duration) string {
		t.Helper()
		out, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", actor, sb.Actor{}, cmd, key, now.Add(delta))
		if err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	old := change(lead, sb.Command{Action: "create", Name: "Alpha", Text: "Old board"}, "old", 0)
	newer := change(sb.Actor{ID: "codex:new"}, sb.Command{Action: "create", Name: "Zulu", Text: "New board"}, "newer", time.Second)
	archivedLead := sb.Actor{ID: "codex:archive"}
	archive := change(archivedLead, sb.Command{Action: "create", Name: "Latest", Text: "Archived board"}, "archive", 2*time.Second)
	change(archivedLead, sb.Command{Action: "archive", Board: archive}, "", 3*time.Second)
	check := func(want []string) {
		t.Helper()
		boards, err := sessionstore.NewBoard(st.DB()).SessionBoards(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, board := range boards {
			got = append(got, board.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("board order = %v, want %v", got, want)
		}
	}
	check([]string{newer, old, archive})
	change(lead, sb.Command{Action: "post", Board: old, Text: "Recent work"}, "post", 4*time.Second)
	check([]string{old, newer, archive})
}

func TestArchiveInactiveSessionBoardRechecksTheRosterAndHandoff(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(1000, 0)
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	newMember := sb.Actor{ID: "claude:joined", Label: "New member"}
	change := func(actor sb.Actor, cmd sb.Command) string {
		t.Helper()
		out, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", actor, sb.Actor{}, cmd, "test", now)
		if err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	id := change(lead, sb.Command{Action: "create", Name: "Stale", Text: "Shared work"})
	read := func() sb.Board {
		t.Helper()
		page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", id, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return page.Board
	}
	tryArchive := func(witness sb.Board, archived bool) {
		t.Helper()
		if err := sessionstore.NewBoard(st.DB()).ArchiveInactiveSessionBoard(ctx, witness, now); err != nil {
			t.Fatal(err)
		}
		if got := read().ArchivedAt > 0; got != archived {
			t.Fatalf("board archived = %t, want %t", got, archived)
		}
	}
	original := read()
	change(newMember, sb.Command{Action: "join", Board: id})
	tryArchive(original, false)
	beforePost := read()
	change(lead, sb.Command{Action: "post", Board: id, Text: "Do not race this post"})
	tryArchive(beforePost, false)
	const handoffID = "00000000-0000-4000-8000-000000000001"
	record := json.RawMessage(`{"session_boards":{"boards":["` + id + `"]}}`)
	if err := proposalstore.NewHandover(st.DB()).CreateOpened(ctx, proposalstore.TableHandoffs, proposalstore.Opened{ID: handoffID, State: "delivered", Record: record, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	witness := read()
	tryArchive(witness, false)
	if _, err := proposalstore.NewHandover(st.DB()).UpdateOpened(ctx, proposalstore.TableHandoffs, handoffID, func(h proposalstore.Opened) (*proposalstore.Opened, []ledger.Event, error) {
		h.Record = json.RawMessage(`{"board_transferred_at":1000,"session_boards":{"boards":["` + id + `"]}}`)
		return &h, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	tryArchive(witness, true)
}

func TestSessionBoardJoiningMovesTheMembership(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	member := sb.Actor{ID: "claude:member", Label: "Member"}
	other := sb.Actor{ID: "codex:other", Label: "Other"}
	change := func(actor, target sb.Actor, command sb.Command, key string, additions ...sb.Actor) string {
		t.Helper()
		result, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", actor, target, command, key, time.Unix(1000, 0), additions...)
		if err != nil {
			t.Fatal(err)
		}
		return result.ID
	}
	old := change(lead, sb.Actor{}, sb.Command{Action: "create", Name: "Old", Text: "Purpose"}, "old")
	next := change(other, sb.Actor{}, sb.Command{Action: "create", Name: "New", Text: "Purpose"}, "new")
	change(member, sb.Actor{}, sb.Command{Action: "join", Board: old}, "")
	change(lead, sb.Actor{}, sb.Command{Action: "post", Board: old, Text: "Earlier discussion"}, "original")
	change(member, sb.Actor{}, sb.Command{Action: "join", Board: next}, "")
	change(sb.Actor{}, sb.Actor{}, sb.Command{Action: "add-members", Board: next}, "", lead)

	for _, actor := range []sb.Actor{member, lead} {
		ids, err := sessionstore.NewBoard(st.DB()).ActiveSessionBoardIDs(ctx, "project", actor.ID)
		if err != nil || !slices.Equal(ids, []string{next}) {
			t.Fatalf("%s belongs to %v, want only %s: %v", actor.ID, ids, next, err)
		}
	}
	page, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", old, 0, 0)
	if err != nil || page.Board.Lead != "" || len(page.Board.Members) != 0 || len(page.Posts) != 1 {
		t.Fatalf("old board after move: %+v, %v", page, err)
	}
	// A replay of the old create's receipt must leave its creator on the new board.
	change(lead, sb.Actor{}, sb.Command{Action: "create", Name: "Old", Text: "Purpose"}, "old")
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "project", lead.ID, old, 0, 0); !errors.Is(err, sb.ErrDenied) {
		t.Fatalf("former Lead regained access: %v", err)
	}
}

func TestSessionBoardLegacyRosterMovesWithoutLosingPosts(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	newOnly := sb.Actor{ID: "claude:new", Label: "New member"}
	change := func(actor, target sb.Actor, command sb.Command, key string, additions ...sb.Actor) string {
		t.Helper()
		result, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", actor, target, command, key, time.Unix(1000, 0), additions...)
		if err != nil {
			t.Fatal(err)
		}
		return result.ID
	}
	old := change(lead, sb.Actor{}, sb.Command{Action: "create", Name: "Old", Text: "Purpose"}, "old")
	change(lead, sb.Actor{}, sb.Command{Action: "post", Board: old, Text: "Earlier discussion"}, "post")
	next := change(sb.Actor{}, newOnly, sb.Command{Action: "create", Name: "New", Text: "Purpose"}, "new")
	// Reproduce the pre-upgrade database: creation time wasn't recorded and
	// seven actors, including the old Lead, were enrolled on both boards.
	if _, err := st.DB().Writer().Exec(`UPDATE session_boards SET created_at=0;
		INSERT INTO session_board_members(board,actor,label) VALUES(?,?,'Lead');`, next, lead.ID); err != nil {
		t.Fatal(err)
	}
	for i := range 23 {
		member := sb.Actor{ID: fmt.Sprintf("codex:old-%02d", i), Label: "Old member", Persona: "architect"}
		if _, err := st.DB().Writer().Exec(`INSERT INTO session_board_members(board,actor,label,persona) VALUES(?,?,?,?)`,
			old, member.ID, member.Label, member.Persona); err != nil {
			t.Fatal(err)
		}
		if i < 6 {
			if _, err := st.DB().Writer().Exec(`INSERT INTO session_board_members(board,actor,label) VALUES(?,?,?)`,
				next, member.ID, member.Label); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := sessionstore.NewBoard(st.DB()).ActiveSessionBoardIDs(ctx, "project", lead.ID)
	if err != nil || !slices.Equal(ids, []string{next}) {
		t.Fatalf("upgraded Lead membership: %v, %v", ids, err)
	}
	source, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", old, 0, 0)
	if err != nil || source.Board.Lead != "" || len(source.Board.Members) != 17 {
		t.Fatalf("upgraded source: %+v, %v", source.Board, err)
	}
	change(sb.Actor{}, sb.Actor{}, sb.Command{Action: "archive", Board: old}, "")
	for range 2 {
		change(sb.Actor{}, sb.Actor{}, sb.Command{Action: "move-members", Source: old, Board: next}, "")
	}
	source, err = sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", old, 0, 0)
	if err != nil || len(source.Board.Members) != 0 || !slices.Equal(source.Posts,
		[]sb.Post{{Seq: 1, Author: lead, Text: "Earlier discussion", At: 1000}}) {
		t.Fatalf("source after roster move: %+v, %v", source, err)
	}
	destination, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", next, 0, 0)
	if err != nil || destination.Board.Lead != newOnly.ID || len(destination.Board.Members) != 25 ||
		!slices.Contains(destination.Board.Members, sb.Actor{ID: "codex:old-22", Label: "Old member", Persona: "architect"}) {
		t.Fatalf("destination after roster move: %+v, %v", destination, err)
	}
}

func TestSessionBoardFullDestinationRollsBackRosterMove(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(1000, 0)
	create := sb.Command{Action: "create", Name: "Board", Text: "Purpose"}
	sourceLead := sb.Actor{ID: "codex:a"}
	sourceMember := sb.Actor{ID: "codex:z"}
	nextLead := sb.Actor{ID: "claude:lead"}
	old, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", sb.Actor{}, sourceLead, create, "old", now, sourceMember)
	if err != nil {
		t.Fatal(err)
	}
	var additions []sb.Actor
	for i := range sb.MaxMembers - 2 {
		additions = append(additions, sb.Actor{ID: fmt.Sprintf("claude:%d", i)})
	}
	next, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "project", sb.Actor{}, nextLead, create, "next", now, additions...)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, "", sb.Actor{}, sb.Actor{},
		sb.Command{Action: "move-members", Board: next.ID, Source: old.ID}, "", now)
	if !errors.Is(err, sb.ErrFull) {
		t.Fatalf("move to nearly full board: %v", err)
	}
	source, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", old.ID, 0, 0)
	if err != nil || source.Board.Lead != sourceLead.ID || len(source.Board.Members) != 2 {
		t.Fatalf("source changed after refusal: %+v, %v", source.Board, err)
	}
	dest, err := sessionstore.NewBoard(st.DB()).SessionBoardPage(ctx, "", "", next.ID, 0, 0)
	if err != nil || len(dest.Board.Members) != sb.MaxMembers-1 {
		t.Fatalf("destination changed after refusal: %+v, %v", dest.Board, err)
	}
}

func TestSessionBoardThreadsReadAcrossPagesAndRetention(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	const project = "project"
	now := time.Now()
	board, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, lead, sb.Actor{},
		sb.Command{Action: "create", Name: "Review", Text: "Share decisions"}, "create", now)
	if err != nil {
		t.Fatal(err)
	}
	post := func(parent int64) int64 {
		t.Helper()
		key := fmt.Sprintf("post-%d", now.UnixNano())
		now = now.Add(time.Nanosecond)
		p, err := sessionstore.NewBoard(st.DB()).ChangeSessionBoard(ctx, project, lead, sb.Actor{},
			sb.Command{Action: "post", Board: board.ID, Text: key, ReplyTo: parent}, key, now)
		if err != nil {
			t.Fatal(err)
		}
		return p.Seq
	}
	read := func(cursor sb.ThreadCursor) sb.ThreadPage {
		t.Helper()
		page, err := sessionstore.NewBoard(st.DB()).SessionBoardThreads(ctx, project, lead.ID, board.ID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	root := post(0)
	for range sb.MaxPageRows + 1 {
		post(0)
	}
	first := post(root)
	for range sb.MaxPageRows {
		post(first)
	}
	last := post(root)
	top := read(sb.ThreadCursor{Seen: first})
	if top.Board.Latest != last || !top.More || len(top.Threads) != sb.MaxPageRows ||
		top.Threads[0] != (sb.Thread{Root: root, Latest: last, Replies: sb.MaxPageRows + 2, Unread: sb.MaxPageRows + 1, FirstUnread: first + 1}) ||
		!slices.ContainsFunc(top.Posts, func(p sb.Post) bool { return p.Seq == root }) {
		t.Fatalf("unexpected overview: %+v", top)
	}
	older := read(sb.ThreadCursor{Before: top.Threads[len(top.Threads)-1].Latest, Seen: first})
	if older.More || len(older.Threads) != 2 || older.Threads[0].Root != 3 || older.Threads[1].Root != 2 {
		t.Fatalf("wrong roots on older page: %+v", older)
	}
	focus := read(sb.ThreadCursor{Root: root, From: last})
	if !focus.Earlier || focus.More || len(focus.Posts) != 1 || focus.Posts[0].Seq != last {
		t.Fatalf("did not jump directly to the requested reply: %+v", focus)
	}
	prior := read(sb.ThreadCursor{Root: root, Before: last})
	if !prior.Earlier || !prior.More || len(prior.Posts) != sb.MaxPageRows || prior.Posts[0].ReplyTo != first {
		t.Fatalf("wrong prior reply page: %+v", prior)
	}
	fromParent := read(sb.ThreadCursor{Root: root, From: first})
	if fromParent.Earlier || !fromParent.More || fromParent.Posts[0].Seq != first {
		t.Fatalf("did not jump back to the parent: %+v", fromParent)
	}
	if _, err := sessionstore.NewBoard(st.DB()).SessionBoardThreads(ctx, project, "codex:unjoined", board.ID, sb.ThreadCursor{}); !errors.Is(err, sb.ErrDenied) {
		t.Fatalf("nonmember read: %v", err)
	}
	for seq := last + 1; seq <= sb.MaxPosts+1; seq++ {
		post(0)
	}
	expired := read(sb.ThreadCursor{Before: last + 1, Seen: first})
	if expired.Threads[0].Root != root || expired.Threads[0].Replies != sb.MaxPageRows+2 ||
		slices.ContainsFunc(expired.Posts, func(p sb.Post) bool { return p.Seq == root }) {
		t.Fatalf("retained replies lost their expired root grouping: %+v", expired)
	}
}
