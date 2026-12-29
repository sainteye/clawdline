package daemon

import ()

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	sb "github.com/sainteye/clawdline/internal/domain/sessionboard"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

func TestIntSessSessionBoardCloudOperationsCrossTheRealDeviceGate(t *testing.T) {
	f := intSessCloudFixture(t)
	now := time.Now()
	lead := sb.Actor{ID: "codex:lead", Label: "Lead"}
	result, err := sessionstore.NewBoard(f.server.store.DB()).ChangeSessionBoard(t.Context(), f.place, lead, sb.Actor{},
		sb.Command{Action: "create", Name: "Cloud acceptance", Text: "See one board"}, "create", now)
	if err != nil {
		t.Fatal(err)
	}
	post := map[string]any{
		"type": "session-boards.change", "session": cloudops.MachineReplySession, "request": "stable-board-post",
		"command": map[string]any{"action": "post", "board": result.ID, "text": "Only once"},
	}
	for _, seq := range []uint64{10, 11} {
		answer, p := f.intSessAsk(t, seq, post)
		if !answer.OK() || intSessBodyOf(t, p)["seq"] != float64(1) {
			t.Fatalf("saved post: %d %s", answer.Status, answer.Payload)
		}
	}
	answer, p := f.intSessAsk(t, 12, map[string]any{
		"type": "session-boards.read", "session": cloudops.MachineReplySession,
		"request": "board-after-post", "board": result.ID,
	})
	if !answer.OK() {
		t.Fatalf("read: %d %s", answer.Status, answer.Payload)
	}
	posts, ok := intSessBodyOf(t, p)["posts"].([]any)
	if !ok || len(posts) != 1 {
		t.Fatalf("duplicated or missing comments: %v", p)
	}
	for seq := 2; seq <= sb.MaxPosts+1; seq++ {
		if _, err := sessionstore.NewBoard(f.server.store.DB()).ChangeSessionBoard(t.Context(), f.place, lead, sb.Actor{},
			sb.Command{Action: "post", Board: result.ID, Text: "Earlier discussion"}, fmt.Sprintf("earlier-%d", seq), now); err != nil {
			t.Fatalf("seed post %d: %v", seq, err)
		}
	}
	original, err := sessionstore.NewBoard(f.server.store.DB()).ChangeSessionBoard(t.Context(), f.place, lead, sb.Actor{},
		sb.Command{Action: "post", Board: result.ID, Text: "From the Session"}, "lead-post", now)
	if err != nil {
		t.Fatal(err)
	}
	post["request"] = "board-reply"
	post["command"] = map[string]any{"action": "post", "board": result.ID, "text": "Reply from the browser", "reply_to": original.Seq}
	answer, p = f.intSessAsk(t, 13, post)
	if !answer.OK() || intSessBodyOf(t, p)["seq"] != float64(original.Seq+1) {
		t.Fatalf("reply: %d %s", answer.Status, answer.Payload)
	}
	f.bridge.AllowCommands = func() bool { return false }
	answer, p = f.intSessAsk(t, 14, map[string]any{
		"type": "session-boards.inbox", "session": cloudops.MachineReplySession, "request": "inbox",
		"board": result.ID, "member": lead.ID, "before": original.Seq + 2,
	})
	if !answer.OK() {
		t.Fatalf("read-only inbox: %d %s", answer.Status, answer.Payload)
	}
	replies, ok := intSessBodyOf(t, p)["posts"].([]any)
	if !ok || len(replies) != 1 || replies[0].(map[string]any)["reply_to"] != float64(original.Seq) {
		t.Fatalf("wrong inbox: %v", p)
	}
	post["request"] = "write-gate-off"
	answer, _ = f.intSessAsk(t, 15, post)
	if answer.OK() {
		t.Fatal("disabled Cloud write admitted a post")
	}
	answer, p = f.intSessAsk(t, 16, map[string]any{
		"type": "session-boards.read", "session": cloudops.MachineReplySession,
		"request": "board-tail", "board": result.ID, "after": original.Seq,
	})
	if !answer.OK() {
		t.Fatalf("read after #%d: %d %s", original.Seq, answer.Status, answer.Payload)
	}
	posts, ok = intSessBodyOf(t, p)["posts"].([]any)
	if !ok || len(posts) != 1 || posts[0].(map[string]any)["seq"] != float64(original.Seq+1) {
		t.Fatalf("wrong board tail: %v", p)
	}
	answer, p = f.intSessAsk(t, 17, map[string]any{
		"type": "session-boards.threads", "session": cloudops.MachineReplySession,
		"request": "board-thread-overview", "board": result.ID, "seen": original.Seq,
	})
	if !answer.OK() {
		t.Fatalf("read-only thread overview: %d %s", answer.Status, answer.Payload)
	}
	overview := intSessBodyOf(t, p)
	threadList, ok := overview["threads"].([]any)
	if !ok || len(threadList) != sb.MaxPageRows ||
		threadList[0].(map[string]any)["root"] != float64(original.Seq) ||
		threadList[0].(map[string]any)["unread"] != float64(1) {
		t.Fatalf("wrong thread overview: %v", overview)
	}
	answer, p = f.intSessAsk(t, 18, map[string]any{
		"type": "session-boards.threads", "session": cloudops.MachineReplySession,
		"request": "board-thread-replies", "board": result.ID, "thread": original.Seq, "from": original.Seq + 1,
	})
	if !answer.OK() {
		t.Fatalf("read-only thread replies: %d %s", answer.Status, answer.Payload)
	}
	replies, ok = intSessBodyOf(t, p)["posts"].([]any)
	if !ok || len(replies) != 1 || replies[0].(map[string]any)["seq"] != float64(original.Seq+1) {
		t.Fatalf("wrong thread replies: %v", p)
	}

}

func TestIntSessSessionBoardRosterMoveCrossesTheDeviceWriteGate(t *testing.T) {
	f := intSessCloudFixture(t)
	now := time.Now()
	lead := sb.Actor{ID: "codex:previous", Label: "Previous Lead"}
	receiver := sb.Actor{ID: "claude:next", Label: "Next Lead"}
	create := func(actor sb.Actor, project, key string) string {
		t.Helper()
		out, err := sessionstore.NewBoard(f.server.store.DB()).ChangeSessionBoard(t.Context(), project, actor, sb.Actor{},
			sb.Command{Action: "create", Name: "Review", Text: "Purpose"}, key, now)
		if err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	old := create(lead, f.place, "old")
	next := create(receiver, f.place, "new")
	foreign := create(sb.Actor{ID: "codex:foreign"}, "other-project", "foreign")
	move := func(seq uint64, source string) int {
		t.Helper()
		answer, _ := f.intSessAsk(t, seq, map[string]any{
			"type": "session-boards.change", "session": cloudops.MachineReplySession,
			"request": fmt.Sprint(seq), "command": map[string]any{"action": "move-members", "source": source, "board": next},
		})
		return answer.Status
	}
	f.bridge.AllowCommands = func() bool { return false }
	if status := move(10, old); status != http.StatusForbidden {
		t.Fatalf("read-only device: status %d", status)
	}
	f.bridge.AllowCommands = func() bool { return true }
	if status := move(11, foreign); status != http.StatusOK {
		t.Fatalf("cross-project move should succeed: status %d", status)
	}
	if status := move(12, old); status != http.StatusOK {
		t.Fatalf("paired device move: status %d", status)
	}
	page, err := sessionstore.NewBoard(f.server.store.DB()).SessionBoardPage(t.Context(), f.place, lead.ID, next, 0, 0)
	if err != nil || page.Board.Lead != receiver.ID || len(page.Board.Members) != 3 {
		t.Fatalf("destination after paired move: %+v, %v", page.Board, err)
	}
}

type intSessCloudStandIn struct {
	bridge cloudops.Bridge
	server *Server
	place  string
}

func intSessCloudFixture(t *testing.T) *intSessCloudStandIn {
	t.Helper()
	s := intSessNew(t)
	project := t.TempDir()
	if _, err := ProjectRegistry(s).Add([]string{project}, time.Now()); err != nil {
		t.Fatal(err)
	}
	local, machine := intSessCredentials(t, s)
	return &intSessCloudStandIn{server: s, place: projects.PlaceID(project), bridge: cloudops.Bridge{
		MachineID:     "mac-01",
		Router:        cloudtransport.Router{Handler: s.Handler(), Authorize: cloudtransport.LocalAuthorizer(local, machine)},
		AllowCommands: func() bool { return true },
	}}
}
func (s *intSessCloudStandIn) intSessAsk(t *testing.T, seq uint64, body map[string]any) (cloudops.Answer, map[string]any) {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	answer := s.bridge.Handle(context.Background(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01",
		Sequence: seq, Plaintext: plaintext})
	var payload map[string]any
	if len(answer.Payload) > 0 {
		if err := json.Unmarshal(answer.Payload, &payload); err != nil {
			t.Fatalf("payload %s: %v", answer.Payload, err)
		}
	}
	return answer, payload
}
func intSessBodyOf(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	out, ok := payload["body"].(map[string]any)
	if !ok {
		t.Fatalf("that answer carries no body: %v", payload)
	}
	return out
}
