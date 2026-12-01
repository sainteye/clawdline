package http

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The observed case: a Claude Code Bot started a long background command
// (`clawdline dev install …`, waiting for a heavy slot) and ended its turn.
// Its chat, the roster and the phone through Cloud must still say a command
// is running, open its output read-only, and show how it exited once it has.
func TestABotCommandThatOutlivesItsTurnShowsRunningUntilItExits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	j := newPAJointFixture(t)
	f := j.f
	ctx := context.Background()

	// The Bot's native Claude Code session, as its binding records it.
	native := "native-command-session"
	store := featurestore.New(f.s.store.ProjectAssistantDatabase())
	x, err := store.Export(ctx, f.key)
	if err != nil {
		t.Fatal(err)
	}
	x.Bot.Key.BotID, x.Bot.ConversationID, x.Bot.Agent = "command-bot", "command-conversation", pa.ClaudeCode
	x.Conversation.Key, x.Conversation.ID = x.Bot.Key, x.Bot.ConversationID
	x.Conversation.Generation, x.Conversation.BindingID, x.Conversation.ActiveTurnID = 1, "claude-binding", ""
	x.Memory.Key = x.Bot.Key
	x.Context.Memory = x.Memory
	fence := pa.Fence{Key: x.Bot.Key, Project: x.Bot.Project, ConversationID: x.Bot.ConversationID, BindingID: "claude-binding", Generation: 1}
	x.Bindings = []pa.ExecutionBinding{{Fence: fence, Agent: pa.ClaudeCode, NativeSessionID: native, MemoryRevision: 1, InstructionRevision: 1}}
	now := time.Now().UTC()
	// The turn that started the command has ended: its reply is the last
	// message and nothing is active.
	x.Messages = []pa.Message{
		{ID: "ask", Fence: fence, Seq: 1, TurnID: "install", Kind: pa.UserMessage, Text: "install the dev build", At: now},
		{ID: "reply", Fence: fence, Seq: 2, TurnID: "install", Kind: pa.AssistantMessage, Text: "Started the dev install in the background.", At: now},
	}
	x.Turns = []pa.Turn{{ID: "install", Fence: fence, MessageID: "ask", State: pa.TurnSucceeded, Instructions: x.Bot.Instructions, MemoryRevision: 1, IdempotencyKey: "send-install"}}
	x.Conversation.LastMessageSeq = 2
	x.Permissions, x.WorkLinks, x.Events, x.Receipts, x.ReadCursors = nil, nil, nil, nil, nil
	if err = store.Restore(ctx, x); err != nil {
		t.Fatal("restore the Claude Code Bot:", err)
	}
	key := x.Bot.Key

	// Claude Code's own files for that session: the transcript announcing the
	// background command, and its output file under /tmp/claude-<uid>.
	path := transcript.ClaudePath(home, f.project, native)
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	started := now.Add(-time.Minute).Truncate(time.Second)
	lines := []map[string]any{
		{"type": "assistant", "timestamp": started.Format(time.RFC3339Nano), "message": map[string]any{"role": "assistant", "content": []any{map[string]any{
			"type": "tool_use", "id": "toolu_install", "name": "Bash",
			"input": map[string]any{"command": "clawdline dev install --rev 107b44177", "run_in_background": true}}}}},
		{"type": "user", "timestamp": started.Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": "toolu_install",
			"content": "Command running in background with ID: b2yfp7ejc. Output is being written to: /tmp/x"}}}},
	}
	var b strings.Builder
	for _, line := range lines {
		raw, _ := json.Marshal(line)
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err = os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	shells := transcript.NewShells()
	tasks := shells.Folder(path)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(filepath.Dir(tasks))) })
	if err = os.MkdirAll(tasks, 0o700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(tasks, "b2yfp7ejc.output")
	if err = os.WriteFile(output, []byte("heavy: waiting for a build slot\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := f.s.projectAssistants.host
	roster := func() (*contract.ProjectAssistantBackgroundWork, string) {
		t.Helper()
		if err := host.RefreshCommands(ctx); err != nil {
			t.Fatal("refresh:", err)
		}
		w := f.request(t, "GET", "/v1/project-assistants?machine_id="+key.MachineID+"&query=&cursor=&page_size=50", f.local, nil)
		paServerOK(t, w)
		var list contract.ProjectAssistantListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, item := range list.Items {
			if item.Bot.Key.BotID == key.BotID {
				return item.BackgroundWork, item.Status
			}
		}
		t.Fatalf("the Bot is not on the roster: %s", w.Body.Bytes())
		return nil, ""
	}
	commands := func(suffix string) contract.ProjectAssistantBackgroundCommandsResponse {
		t.Helper()
		w := f.request(t, "GET", "/v1/project-assistants/"+key.BotID+"/commands"+suffix, f.local, nil)
		paServerOK(t, w)
		var got contract.ProjectAssistantBackgroundCommandsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	// While it runs: the roster counts it, the chat lists it with its label
	// and start, and its output opens.
	// Its turn ended, yet the roster shows it working.
	if work, status := roster(); work == nil || work.Commands != 1 || status != "working" {
		t.Fatalf("roster while running = %+v %q, want working with one command", work, status)
	}
	list := commands("?machine_id=" + key.MachineID)
	if len(list.Commands) != 1 || list.Commands[0].ID != "b2yfp7ejc" || list.Commands[0].Ended ||
		list.Commands[0].Command != "clawdline dev install --rev 107b44177" || list.Commands[0].StartedAt != started.Unix() {
		t.Fatalf("chat list while running = %+v", list.Commands)
	}
	opened := commands("/b2yfp7ejc?machine_id=" + key.MachineID + "&bytes=4096")
	if opened.Output == nil || opened.Output.Ended || !strings.Contains(opened.Output.Text, "waiting for a build slot") {
		t.Fatalf("output while running = %+v", opened.Output)
	}

	// The phone reads the same through Cloud, as a read-only device.
	bridge := cloudops.Bridge{MachineID: key.MachineID, Router: f.cloudRouter(), AllowCommands: func() bool { return true }}
	sequence := 0
	cloud := func(word string, fields map[string]any) json.RawMessage {
		t.Helper()
		sequence++
		fields["type"], fields["session"], fields["request"] = "project-assistants."+word, cloudops.MachineReplySession, fmt.Sprintf("cloud-command-%d", sequence)
		plain, _ := json.Marshal(fields)
		pub, e := base64.StdEncoding.DecodeString(j.pins["reader"].PublicKey)
		if e != nil {
			t.Fatal(e)
		}
		answer := bridge.Handle(ctx, cloudops.Command{Channel: "ctl/" + key.MachineID, Class: cloudops.ClassCtl, Sender: "reader", VerifiedKey: ed25519.PublicKey(pub), Sequence: uint64(sequence), Plaintext: plain})
		var envelope struct {
			Body json.RawMessage `json:"body"`
		}
		if e = json.Unmarshal(answer.Payload, &envelope); e != nil || !answer.OK() {
			t.Fatalf("%s through Cloud: %d %s", word, answer.Status, answer.Payload)
		}
		return envelope.Body
	}
	var viaCloud contract.ProjectAssistantBackgroundCommandsResponse
	raw := cloud("command-output", map[string]any{"key": paWireBotKey(key), "id": "b2yfp7ejc", "bytes": 4096})
	if json.Unmarshal(raw, &viaCloud) != nil || len(viaCloud.Commands) != 1 || viaCloud.Output == nil || !strings.Contains(viaCloud.Output.Text, "build slot") {
		t.Fatalf("Cloud command output = %s", raw)
	}

	// It exits: the roster returns to the Bot's own state, and the chat
	// keeps the command with its exit status.
	if err = os.WriteFile(output, []byte("heavy: waiting for a build slot\ninstalled v3.3.0-dev.107b441\n\n[exited with code 0]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if work, status := roster(); work != nil && work.Commands != 0 || status != "idle" {
		t.Fatalf("roster after exit = %+v %q, want idle with no running command", work, status)
	}
	list = commands("?machine_id=" + key.MachineID)
	if len(list.Commands) != 1 || !list.Commands[0].Ended || list.Commands[0].Stopped || list.Commands[0].ExitCode != 0 {
		t.Fatalf("chat list after exit = %+v, want ended with exit 0", list.Commands)
	}
	raw = cloud("commands", map[string]any{"key": paWireBotKey(key)})
	if json.Unmarshal(raw, &viaCloud) != nil || len(viaCloud.Commands) != 1 || !viaCloud.Commands[0].Ended {
		t.Fatalf("Cloud list after exit = %s", raw)
	}
	if f.providerCalls.Load() != 0 {
		t.Fatal("reading commands started a native provider")
	}
}
