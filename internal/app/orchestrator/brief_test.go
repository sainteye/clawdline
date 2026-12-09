package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestBotBriefDescribesInactivityEvenWithLegacyTimeout(t *testing.T) {
	b, _ := newTestBroker(t)
	r := brokerstate.Record{Title: "Work through delivery", TimeoutMinutes: 60, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{}}}
	brief := b.Dispatch.ChildBrief(r, b.Ledger.Dir)
	if !strings.Contains(brief, "without observed progress") || !strings.Contains(brief, "沒有可觀察到的進展") ||
		strings.Contains(brief, "You have 60 minutes") || strings.Contains(brief, "Timeout: 60") {
		t.Fatalf("worker briefing describes the wrong deadline:\n%s", brief)
	}
	r.Callback = &model.Callback{}
	if r.Deadline().IsZero() {
		t.Fatal("the Bot's explicit command callback lost its deadline")
	}
}

type credentialLaunchRecorder struct {
	openingLauncher
	command string
}

func (l *credentialLaunchRecorder) NewTmuxSession(_ context.Context, _, _, cmd string) (string, error) {
	l.command = cmd
	return l.pane, nil
}

func TestTerminalDispatchKeepsCredentialOutOfFirstInput(t *testing.T) {
	for _, assistant := range []session.Assistant{session.AssistantClaude, session.AssistantCodex} {
		t.Run(string(assistant), func(t *testing.T) {
			b, ctx := newTestBroker(t)
			id := "b7000000-0000-4000-8000-000000000040"
			launcher := &credentialLaunchRecorder{openingLauncher: openingLauncher{pane: "%40"}}
			b.Host.Launcher = launcher
			b.Host.Live = func(context.Context) []session.Session {
				return []session.Session{
					{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
					{ID: launcher.pane, Assistant: assistant},
				}
			}
			var messages []string
			termIO(b).OnType = func(_ context.Context, _ string, line string) error {
				messages = append(messages, line)
				return nil
			}
			writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": string(assistant)})
			out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
			if err != nil || out.Record.State != model.StateSpawning {
				t.Fatalf("dispatch did not spawn: state %v, error %v", out.Record.State, err)
			}
			if len(messages) != 1 || !strings.HasPrefix(messages[0], "You are a Clawdline CHILD agent for task ") || !strings.Contains(messages[0], id) || !strings.Contains(messages[0], "/CHILD.md") {
				t.Fatal("expected one first input identifying the task and its briefing")
			}
			if strings.Contains(messages[0], w1Secret) || strings.Contains(launcher.command, w1Secret) {
				t.Fatal("synthetic credential reached first input or launch command")
			}
			input, err := json.Marshal(messages[0])
			if err != nil {
				t.Fatal(err)
			}
			raw := `{"type":"user","message":{"content":` + string(input) + `}}`
			read := transcript.ReadClaude
			if assistant == session.AssistantCodex {
				raw = `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":` + string(input) + `}}}`
				read = transcript.ReadCodex
			}
			path := filepath.Join(t.TempDir(), "record.jsonl")
			if err := os.WriteFile(path, []byte(raw+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			page, err := read(path, 10)
			if err != nil || len(page.Entries) != 1 || page.Entries[0].Kind != transcript.KindUser ||
				page.Entries[0].Text != messages[0] || strings.Contains(raw, w1Secret) {
				t.Fatalf("synthetic provider record did not retain only the delivered input: %v", err)
			}
		})
	}
}

// briefTestRecord is a task as admission leaves it: instructions with a
// heading and a code fence of their own, declared writes, deliverables.
func briefTestRecord() brokerstate.Record {
	return brokerstate.Record{ID: "b7000000-0000-4000-8000-000000000001", Title: "shorter protocol", Kind: "custom",
		TimeoutMinutes: 240, ProjectDir: "/p", Assistant: "claude",
		Instructions: "Cut the protocol.\n\n## Deliver\n1. a thing\n\n```go\nfunc x() {}\n```\nmarker-7f3a",
		Claims:       []string{"internal/a.go", "docs/b.md"},
		Deliverables: []string{"docs/b.md"},
		Root:         &model.RootRef{SessionID: "conv", Assistant: "claude"}}
}

// A child reads one file. It was reading CHILD.md and then task.json, 2.4
// times a session on average (measured on 2026-09-26), for a title and
// instructions the broker already had in hand when it wrote CHILD.md.
func TestTheBriefingCarriesTheTaskItself(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			Executable: "/opt/clawdline",
		},
	})
	r := briefTestRecord()
	brief := b.Dispatch.ChildBrief(r, "/p")

	for _, want := range append([]string{r.Instructions, r.Title, "custom", "240 minutes"},
		append(r.Claims, r.Deliverables...)...) {
		if !strings.Contains(brief, want) {
			t.Errorf("CHILD.md does not carry %q", want)
		}
	}
	// The instructions' own fence cannot close the one they sit in, and
	// their heading is not one of the briefing's.
	if !strings.Contains(brief, "````") {
		t.Error("instructions holding a ``` fence are wrapped in a fence they can close")
	}

	// task.json is named once, as the daemon's copy the child need not read.
	var named []string
	for _, line := range strings.Split(brief, "\n") {
		if strings.Contains(line, "task.json") {
			named = append(named, line)
		}
	}
	if len(named) != 1 || !strings.Contains(named[0], "need not read it") {
		t.Errorf("CHILD.md names task.json on %d line(s), want one saying it need not be read: %q", len(named), named)
	}
	if strings.Contains(brief, "read that file now") {
		t.Error("CHILD.md still tells the child to read task.json")
	}
}

// Signing is one command and one sentence. The curl recipe and the
// accepted.json paragraph are the command's to know.
func TestTheBriefingSignsWithOneCommand(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			Executable: "/opt/clawdline",
			Port:       7791,
		},
	})
	r := briefTestRecord()
	brief := b.Dispatch.ChildBrief(r, "/p")
	want := "'/opt/clawdline' task accept --port 7791 '" + b.Ledger.Resources.Tasks.Path(r.ID) + "'"
	if !strings.Contains(brief, want) {
		t.Errorf("CHILD.md does not sign with %q", want)
	}
	for _, gone := range []string{"/accepted \\", "accepted.json"} {
		if strings.Contains(brief, gone) {
			t.Errorf("CHILD.md still carries %q", gone)
		}
	}
}

func TestWorktreeBriefFollowsCommitCapability(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
	})
	record := codexCommitFixture(t)
	for _, tc := range []struct {
		name, assistant, mode string
		canCommit             bool
	}{
		{"codex edits", "codex", "edits", true},
		{"codex full", "codex", "full", true},
		{"codex ask", "codex", "ask", false},
		{"claude", "claude", "full", true},
		{"grok", "grok", "full", true},
		{"gemini", "antigravity", "full", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := record
			r.Assistant, r.PermissionMode = tc.assistant, tc.mode
			brief := b.Dispatch.ChildBrief(r, r.Worktree.Path)
			if got := strings.Contains(brief, "**Commit early and often, on this branch only.**"); got != tc.canCommit {
				t.Errorf("commit instruction = %v, want %v", got, tc.canCommit)
			}
			wantNoCommit := !tc.canCommit && tc.mode != "ask"
			if got := strings.Contains(brief, "**Do not commit**"); got != wantNoCommit {
				t.Errorf("no-commit instruction = %v, want %v", got, wantNoCommit)
			}
			if tc.mode == "ask" && !strings.Contains(brief, "Commit on this branch only if your native Git permissions allow it.") {
				t.Error("ask brief does not defer to native Git permissions")
			}
			if !strings.Contains(brief, "Do not push, switch branches, rebase, merge, hard-reset, stash, or run any `git worktree` command.") {
				t.Error("brief omitted the branch restrictions")
			}
		})
	}
}

// The completion notice's human half is a pointer, not a manual: which task,
// how it ended, how many leftovers, and the one command. Its machine half
// keeps what a machine reads and nothing the sentence or the command says
// again (version 3).
func TestTheCompletionNoticeIsShort(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
	})
	r := brokerstate.Record{ID: "b7000000-0000-4000-8000-000000000002", Title: strings.Repeat("t", 60), State: model.StateSuccess,
		Notice: &model.Notice{ID: "n-0123456789abcdef"},
		Claims: []string{"a.go"}, LeaseScope: brokerstate.LeaseWorktree,
		Worktree: &brokerstate.Worktree{Branch: "clawdline/task/b7000000-0000-4000-8000-000000000002",
			Path: "/Users/someone/.config/clawdline-next/worktrees/clawdline-3b9e26c1/b7000000-0000-4000-8000-000000000002"},
		Landing: &brokerstate.Landing{State: model.LandingPending, Settlement: brokerstate.SettlementEmpty},
		Result: &taskdir.Result{Status: "success", Leftovers: []work.Leftover{
			{Title: "one"}, {Title: "two"}, {Title: "three"}}}}

	wire, err := b.Beat.NoticeWire(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(wire, "<clawdline-notice>"), "</clawdline-notice>")
	var fields map[string]any
	if err := json.Unmarshal([]byte(inner), &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"protocol", "version", "kind", "task", "state", "leftovers", "body", "notice_id"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("the notice lost its %q", key)
		}
	}
	for _, key := range []string{"audience", "result_path", "ack_path", "child_may_still_write", "claims_released",
		"outstanding"} {
		if _, ok := fields[key]; ok {
			t.Errorf("the notice still carries %q", key)
		}
	}
	body, _ := fields["body"].(string)
	for _, want := range []string{"clawdline task show " + r.ID, "that closes this notice",
		"3 leftover", "nothing is committed", r.Worktree.Path} {
		if !strings.Contains(body, want) {
			t.Errorf("the body does not say %q:\n%s", want, body)
		}
	}
	for _, gone := range []string{"result.json", "/v1/orchestrator/proposals", "/completion/ack", "task ack"} {
		if strings.Contains(body, gone) {
			t.Errorf("the body still spells out %q:\n%s", gone, body)
		}
	}
	// The ceiling: the title and the checkout path are the task's, and the
	// rest is ours. It was 1,000 bytes of ours before. The id inside the
	// `clawdline task land` an empty branch is offered is the task's too: the
	// line used to name an action without a command, which was shorter only
	// because nobody could run it.
	if !strings.Contains(body, "clawdline task land "+r.ID+" abandoned") {
		t.Errorf("an empty branch is not offered the command that abandons it:\n%s", body)
	}
	if ours := len(body) - len(r.Title) - len(r.Worktree.Path) - len(r.Worktree.Branch) - len(r.ID); ours > 330 {
		t.Errorf("the body spends %d bytes of its own, want at most 330:\n%s", ours, body)
	}
}

// CHILD.md carries this task and points at the protocol every child shares;
// the protocol itself is `clawdline guide child`, read once instead of on
// every call. The result.json contract stays, because a child that never
// reads the guide must still be able to finish.
func TestTheBriefingPointsAtTheSharedProtocolInsteadOfCarryingIt(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			Executable: "/opt/clawdline",
			Port:       7791,
		},
	})
	r := briefTestRecord()
	r.Persona = "backend"
	brief := b.Dispatch.ChildBrief(r, "/p")
	for _, want := range []string{"`'/opt/clawdline' guide child`", "result.json.tmp", `"clawdline_protocol": 1`,
		"'/opt/clawdline' task finish --port 7791", "task progress", "task notify"} {
		if !strings.Contains(brief, want) {
			t.Errorf("CHILD.md does not carry %q", want)
		}
	}
	guide := dispatchsvc.ChildGuide()
	for _, shared := range []string{"private progress receipt", "You are the bottom of this tree",
		"command screening", "the paragraph you were going to write anyway", "Do the cheapest verification pass"} {
		if strings.Contains(brief, shared) {
			t.Errorf("CHILD.md still carries the shared protocol's %q", shared)
		}
		if !strings.Contains(guide, shared) {
			t.Errorf("clawdline guide child does not carry %q", shared)
		}
	}
	// A persona is the launch's system prompt; the briefing does not repeat it.
	if strings.Contains(brief, "Clawdline persona") || strings.Contains(brief, "Backend Engineer") {
		t.Error("CHILD.md carries the persona the system prompt already has")
	}
	// The guide is the same for every task: nothing of one is in it.
	for _, particular := range []string{r.ID, "/opt/clawdline", "7791", "<TASK_SECRET>"} {
		if strings.Contains(guide, particular) {
			t.Errorf("clawdline guide child carries the task-particular %q", particular)
		}
	}
}

func TestEnvironmentBlockedBuildKeepsAResumableFailureContract(t *testing.T) {
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.New(t.TempDir())},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			Executable: "/opt/clawdline",
			Port:       7791,
		},
	})
	brief := b.Dispatch.ChildBrief(briefTestRecord(), "/p")
	for _, want := range []string{"shared dependency directory is not writable", "status: failure",
		"verification.last: fail", "command to rerun", "changed source paths",
		"commit state", "keep changes here"} {
		if !strings.Contains(brief, want) {
			t.Errorf("blocked build contract is missing %q", want)
		}
	}
}
