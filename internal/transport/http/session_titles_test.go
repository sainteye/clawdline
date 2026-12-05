package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestMachineListUsesTheSingleMachineSnapshotAndItsRowStatus(t *testing.T) {
	item := session.Session{ID: "%41", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateWorking, Label: "Readable title", CWD: "/project",
		Line: "private work detail", ConversationID: "conversation-41", Persona: "product-manager"}
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	rec := httptest.NewRecorder()
	s.sessions(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("machine list: %d %s", rec.Code, rec.Body)
	}
	var payload struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Sessions) != 1 {
		t.Fatalf("machine list payload: %v %s", err, rec.Body)
	}
	row := payload.Sessions[0]
	status, _ := row["status"].(map[string]any)
	if row["assistant"] != "codex" || row["id"] != "%41" || row["title"] == nil || row["title"] == "" || row["line"] != nil ||
		row["menu"] != nil || row["agents"] != nil || row["shells"] != nil {
		t.Fatalf("machine list leaked content or lost identity: %v", row)
	}
	if status == nil || status["line"] != "private work detail" || status["work_state"] == nil ||
		status["sessionId"] != "conversation-41" || status["persona"] != "product-manager" {
		t.Fatalf("machine list dropped the original status line: %v", row)
	}
}

func TestBothSessionListsShowTheBotDispatcher(t *testing.T) {
	recorded := pa.Appearance{Shape: pa.Hex, Color: "#75c6a5"}
	current := pa.Appearance{Shape: pa.Wedge, Color: "#7eafff"}
	for _, tc := range []struct {
		name, recordedName, currentName, wantName string
		recordedLook                              pa.Appearance
		wantLook                                  *pa.Appearance
	}{
		{"recorded at admission", "Dispatcher at admission", "Renamed dispatcher", "Dispatcher at admission", recorded, &recorded},
		{"legacy with recorded name", "Dispatcher at admission", "Renamed dispatcher", "Dispatcher at admission", pa.Appearance{}, &current},
		{"legacy with key only", "", "Dispatcher in roster", "Dispatcher in roster", pa.Appearance{}, &current},
		{"no longer resolvable", "", "", "", pa.Appearance{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const child, title, sessionTitle = "conversation-41", "Restore drafts after reconnecting", "Draft recovery workspace"
			root := t.TempDir()
			target := filepath.Join(root, "drafts")
			item := session.Session{ID: "%41", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
				State: session.StateWorking, ConversationID: child, CWD: filepath.Join(root, "worker"),
				Rungs: session.LabelRungs{Conversation: sessionTitle}}
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: root}
			s.icons = &icon.Registry{}
			const projectName, accent = "Draft Editor", "#225588"
			cell := accent
			s.icons.SetMirror(func(dir string) (icon.Grid, string, bool) {
				return icon.Grid{Accent: accent, Cells: [][]*string{{&cell}}}, projectName, dir == target
			})
			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			if tc.currentName != "" {
				db := s.store.ProjectAssistantDatabase()
				if err := (projectassistantstore.Installer{}).Install(ctx, db); err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(struct{ Bot pa.Bot }{Bot: pa.Bot{Key: key, Name: tc.currentName, Appearance: current}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ExecContext(ctx, `INSERT INTO project_assistant_bots(machine,bot,version,data) VALUES(?,?,?,?)`,
					key.MachineID, key.BotID, 1, body); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now()
			task := orchestrator.Record{Protocol: orchestrator.Protocol, ID: "e1111111-1111-4111-8111-000000000041",
				Title: title, Assistant: "codex", State: orchestrator.StateBriefed, ProjectDir: target,
				CreatedAt: now, ChildTerminalID: item.ID, ChildConversationID: child, ChildBackend: "tmux",
				AssistantOwner: &orchestrator.AssistantOwner{Fence: pa.Fence{Key: key}, BotName: tc.recordedName, BotAppearance: tc.recordedLook}}
			if err := s.store.SaveBrokerTaskWithNotice(ctx, store.BrokerRow{ID: task.ID, Project: task.ProjectDir,
				Assistant: task.Assistant, State: string(task.State), CreatedAt: now, UpdatedAt: now, Record: task.Encode()}, nil, nil); err != nil {
				t.Fatal(err)
			}
			for _, tcRead := range []struct{ path, labelKey string }{{"/v1/sessions", "label"}, {"/v1/sessions?parts=list", "title"}} {
				rec := httptest.NewRecorder()
				s.sessions(rec, httptest.NewRequest(http.MethodGet, tcRead.path, nil))
				var payload struct {
					Sessions []map[string]any `json:"sessions"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || rec.Code != http.StatusOK || len(payload.Sessions) != 1 {
					t.Fatalf("%s: %v %s", tcRead.path, err, rec.Body)
				}
				row := payload.Sessions[0]
				dispatch, present := row["bot_dispatch"].(map[string]any)
				name, _ := dispatch["name"].(string)
				if row[tcRead.labelKey] != sessionTitle || !present || dispatch["task_title"] != title || name != tc.wantName {
					t.Fatalf("%s: want Session %q, task %q, Bot %q: %s", tcRead.path, sessionTitle, title, tc.wantName, rec.Body)
				}
				project, _ := dispatch["project"].(map[string]any)
				projectIcon, _ := project["icon"].(map[string]any)
				if project["key"] != target || project["name"] != projectName || projectIcon["accent"] != accent {
					t.Fatalf("project heading = %v, want broker target %q, name %q and icon %q", project, target, projectName, accent)
				}
				dispatcher, _ := dispatch["dispatcher"].(map[string]any)
				if dispatcher["machine_id"] != key.MachineID || dispatcher["bot_id"] != key.BotID {
					t.Fatalf("dispatcher identity = %v, want %v", dispatcher, key)
				}
				appearance, hasAppearance := dispatch["appearance"].(map[string]any)
				if hasAppearance != (tc.wantLook != nil) || hasAppearance &&
					(appearance["shape"] != string(tc.wantLook.Shape) || appearance["color"] != tc.wantLook.Color) {
					t.Fatalf("%s: Bot appearance = %v, want %+v", tcRead.path, appearance, tc.wantLook)
				}
			}
		})
	}
}

func TestBothSessionListsShowTheBotDispatcherForOpenedRoots(t *testing.T) {
	recorded := pa.Appearance{Shape: pa.Hex, Color: "#75c6a5"}
	current := pa.Appearance{Shape: pa.Wedge, Color: "#7eafff"}
	pid := os.Getpid()
	started := ownrecords.ProcessStart(pid)
	if started.IsZero() {
		t.Skip("process start time unavailable on this platform")
	}
	for _, tc := range []struct {
		name, recordedName, currentName, wantName string
		recordedLook                              pa.Appearance
		wantLook                                  *pa.Appearance
	}{
		{"recorded at admission", "Dispatcher at admission", "Renamed dispatcher", "Dispatcher at admission", recorded, &recorded},
		{"legacy with recorded name", "Dispatcher at admission", "Renamed dispatcher", "Dispatcher at admission", pa.Appearance{}, &current},
		{"legacy with key only", "", "Dispatcher in roster", "Dispatcher in roster", pa.Appearance{}, &current},
		{"no longer resolvable", "", "", "", pa.Appearance{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const child, title, sessionTitle = "conversation-42", "Restore drafts after reconnecting", "Raw codex title"
			root := t.TempDir()
			target := filepath.Join(root, "drafts")
			item := session.Session{ID: "%42", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
				PID: pid, State: session.StateWorking, ConversationID: child, CWD: target,
				Rungs: session.LabelRungs{Conversation: sessionTitle}}
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: root}
			s.icons = &icon.Registry{}
			const projectName, accent = "Draft Editor", "#225588"
			cell := accent
			s.icons.SetMirror(func(dir string) (icon.Grid, string, bool) {
				return icon.Grid{Accent: accent, Cells: [][]*string{{&cell}}}, projectName, dir == target
			})
			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			if tc.currentName != "" {
				db := s.store.ProjectAssistantDatabase()
				if err := (projectassistantstore.Installer{}).Install(ctx, db); err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(struct{ Bot pa.Bot }{Bot: pa.Bot{Key: key, Name: tc.currentName, Appearance: current}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ExecContext(ctx, `INSERT INTO project_assistant_bots(machine,bot,version,data) VALUES(?,?,?,?)`,
					key.MachineID, key.BotID, 1, body); err != nil {
					t.Fatal(err)
				}
			}
			now := started
			appearanceJSON := ""
			if tc.recordedLook != (pa.Appearance{}) {
				appearanceJSON = fmt.Sprintf(`,"bot_appearance":{"shape":%q,"color":%q}`, tc.recordedLook.Shape, tc.recordedLook.Color)
			}
			rawAssignment := fmt.Sprintf(`{"id":"e2222222-2222-4222-8222-000000000042","request_id":"req-42","assistant":"codex","project_dir":%q,"label":%q,"state":"briefed","created_at":%d,"ownership":"independent_root","executor":{"terminal_id":%q,"backend":"tmux","opened_at":%d},"briefed_at":%d,"bot_owner":{"fence":{"key":{"machine_id":%q,"bot_id":%q}},"turn_id":"turn-1","command":{"key":{"machine_id":%q,"bot_id":%q},"operation":"dispatch_work","idempotency_key":"k-1"},"request_hash":"h-1","bot_name":%q%s}}`,
				target, title, now.Unix(), item.ID, now.Unix()-1, now.Unix()+1, key.MachineID, key.BotID, key.MachineID, key.BotID, tc.recordedName, appearanceJSON)
			if err := s.store.CreateOpened(ctx, store.TableRootAssignments, store.Opened{
				ID: "e2222222-2222-4222-8222-000000000042", State: orchestrator.AssignmentBriefed,
				CreatedAt: now, UpdatedAt: now, Record: json.RawMessage(rawAssignment),
			}, nil); err != nil {
				t.Fatal(err)
			}
			for _, tcRead := range []struct{ path, labelKey string }{{"/v1/sessions", "label"}, {"/v1/sessions?parts=list", "title"}} {
				rec := httptest.NewRecorder()
				s.sessions(rec, httptest.NewRequest(http.MethodGet, tcRead.path, nil))
				var payload struct {
					Sessions []map[string]any `json:"sessions"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || rec.Code != http.StatusOK || len(payload.Sessions) != 1 {
					t.Fatalf("%s: %v %s", tcRead.path, err, rec.Body)
				}
				row := payload.Sessions[0]
				dispatch, present := row["bot_dispatch"].(map[string]any)
				name, _ := dispatch["name"].(string)
				if row[tcRead.labelKey] != title || !present || dispatch["task_title"] != nil || name != tc.wantName {
					t.Fatalf("%s: want Root %q, Bot %q without task_title: %s", tcRead.path, title, tc.wantName, rec.Body)
				}
				project, _ := dispatch["project"].(map[string]any)
				projectIcon, _ := project["icon"].(map[string]any)
				if project["key"] != target || project["name"] != projectName || projectIcon["accent"] != accent {
					t.Fatalf("project heading = %v, want broker target %q, name %q and icon %q", project, target, projectName, accent)
				}
				dispatcher, _ := dispatch["dispatcher"].(map[string]any)
				if dispatcher["machine_id"] != key.MachineID || dispatcher["bot_id"] != key.BotID {
					t.Fatalf("dispatcher identity = %v, want %v", dispatcher, key)
				}
				appearance, hasAppearance := dispatch["appearance"].(map[string]any)
				if hasAppearance != (tc.wantLook != nil) || hasAppearance &&
					(appearance["shape"] != string(tc.wantLook.Shape) || appearance["color"] != tc.wantLook.Color) {
					t.Fatalf("%s: Bot appearance = %v, want %+v", tcRead.path, appearance, tc.wantLook)
				}
			}
		})
	}
}

func TestOwnedACPRootKeepsBotDispatcherAfterRestartOrHistoryLoad(t *testing.T) {
	pid := os.Getpid()
	started := ownrecords.ProcessStart(pid)
	if started.IsZero() {
		t.Skip("process start time unavailable on this platform")
	}
	for _, tc := range []struct {
		name      string
		terminal  string
		backend   session.Backend
		pid       int
		openedAt  int64
		briefedAt int64
		convID    string
		wantMatch bool
	}{
		{
			name:     "owned ACP respawned after daemon restart",
			terminal: "owned:acp:synthetic-acp-root", backend: session.BackendOwned,
			pid: pid, openedAt: started.Unix() - 1800, briefedAt: started.Unix() - 1798,
			convID: "conv-acp-1", wantMatch: true,
		},
		{
			name:     "owned ACP resting in saved history with PID 0",
			terminal: "owned:acp:synthetic-acp-root", backend: session.BackendOwned,
			pid: 0, openedAt: started.Unix() - 1800, briefedAt: started.Unix() - 1798,
			convID: "conv-acp-1", wantMatch: true,
		},
		{
			name:     "owned ACP with PID 0 and empty conversation is rejected",
			terminal: "owned:acp:synthetic-acp-root", backend: session.BackendOwned,
			pid: 0, openedAt: started.Unix() - 1800, briefedAt: started.Unix() - 1798,
			convID: "", wantMatch: false,
		},
		{
			name:     "owned ACP process older than launch is rejected",
			terminal: "owned:acp:synthetic-acp-root", backend: session.BackendOwned,
			pid: pid, openedAt: started.Unix() + 60, briefedAt: started.Unix() + 62,
			convID: "conv-acp-1", wantMatch: false,
		},
		{
			name:     "tmux pane reused after briefing window stays rejected",
			terminal: "%42", backend: session.BackendTmux,
			pid: pid, openedAt: started.Unix() - 1800, briefedAt: started.Unix() - 1798,
			convID: "conv-tmux-1", wantMatch: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const title, fallbackTitle = "Bot can install dev and deploy", "Auto generated title"
			root := t.TempDir()
			target := filepath.Join(root, "clawdline")
			item := session.Session{
				ID: tc.terminal, Backend: tc.backend, Assistant: session.AssistantAntigravity,
				PID: tc.pid, State: session.StateWorking, ConversationID: tc.convID, CWD: target,
				Rungs: session.LabelRungs{Thread: fallbackTitle},
			}
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: root}
			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			rawAssignment := fmt.Sprintf(`{"id":"e3333333-3333-4333-8333-000000000001","request_id":"req-acp","assistant":"antigravity","project_dir":%q,"label":%q,"state":"briefed","created_at":%d,"ownership":"independent_root","executor":{"terminal_id":%q,"backend":%q,"opened_at":%d},"briefed_at":%d,"bot_owner":{"fence":{"key":{"machine_id":%q,"bot_id":%q}},"turn_id":"turn-1","command":{"key":{"machine_id":%q,"bot_id":%q},"operation":"dispatch_work","idempotency_key":"k-acp"},"request_hash":"h-acp","bot_name":"Fixture Bot","bot_appearance":{"shape":"hex","color":"#d29ac4"}}}`,
				target, title, tc.openedAt, tc.terminal, string(tc.backend), tc.openedAt, tc.briefedAt, key.MachineID, key.BotID, key.MachineID, key.BotID)
			if err := s.store.CreateOpened(ctx, store.TableRootAssignments, store.Opened{
				ID: "e3333333-3333-4333-8333-000000000001", State: orchestrator.AssignmentBriefed,
				CreatedAt: time.Unix(tc.openedAt, 0), UpdatedAt: time.Unix(tc.briefedAt, 0),
				Record: json.RawMessage(rawAssignment),
			}, nil); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			s.sessions(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions", nil))
			var payload struct {
				Sessions []map[string]any `json:"sessions"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || rec.Code != http.StatusOK || len(payload.Sessions) != 1 {
				t.Fatalf("sessions = %d %v %s", rec.Code, err, rec.Body)
			}
			row := payload.Sessions[0]
			dispatch, hasDispatch := row["bot_dispatch"].(map[string]any)
			if hasDispatch != tc.wantMatch {
				t.Fatalf("bot_dispatch present = %t, want %t: %s", hasDispatch, tc.wantMatch, rec.Body)
			}
			if tc.wantMatch && (row["label"] != title || dispatch["name"] != "Fixture Bot") {
				t.Fatalf("want label %q and Bot Fixture Bot, got %s", title, rec.Body)
			}
		})
	}
}

// The Cloud list stands in for the signed status rows during a gap, so it
// names the machine's Clawdfather the way they do.
func TestMachineListNamesTheMachineWorkspaceSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	item := session.Session{ID: "%42", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, Label: "Its own title", CWD: projects.MachineWorkspace(dir)}
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: dir}
	rec := httptest.NewRecorder()
	s.sessions(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
	var payload struct {
		Sessions []struct {
			Assistant string         `json:"assistant"`
			Status    map[string]any `json:"status"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Sessions) != 1 {
		t.Fatalf("machine list payload: %v %s", err, rec.Body)
	}
	if payload.Sessions[0].Assistant != "claude" || payload.Sessions[0].Status["machine_scope"] != true {
		t.Fatalf("machine list lost the Clawdfather's scope: %s", rec.Body)
	}
}

func TestFreshMachineListReadsAfterTheRequestInsteadOfTheHeldSnapshot(t *testing.T) {
	p := &pane{s: session.Session{ID: "%41", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateIdle, Label: "Before"}}
	s := paneServer(t, p)
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	read := func(path string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.sessions(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("machine list: %d %s", rec.Code, rec.Body)
		}
	}
	read("/v1/sessions?parts=list")
	builds := s.lists().sessions.builds.Load()
	read("/v1/sessions?parts=list")
	if got := s.lists().sessions.builds.Load(); got != builds {
		t.Fatalf("ordinary list rebuilt the held snapshot: %d -> %d", builds, got)
	}
	read("/v1/sessions?parts=list&fresh=1")
	if got := s.lists().sessions.builds.Load(); got != builds+1 {
		t.Fatalf("fresh list did not start a new build: %d -> %d", builds, got)
	}
}

// A title chosen in Session Info is durable in this daemon's own config, is
// the first label rung on the fleet list, and clearing it reveals the title the
// conversation had before. Nothing is written to the retired app's store.
func TestASessionTitleIsSavedShownAndCleared(t *testing.T) {
	item := session.Session{
		ID: "%41", TTY: "ttys041", Backend: session.BackendTmux,
		Assistant: session.AssistantCodex, State: session.StateIdle,
		Label: "Original title", Rungs: session.LabelRungs{Conversation: "Original title"},
	}
	p := &pane{s: item}
	s := paneServer(t, p)
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	s.icons = &icon.Registry{}

	rec := act(t, s, "title", item.ID, "title-1", `{"title":"  Release\n  helper  "}`)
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

	v, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	rows := ownSessionTitles(v, time.Now())
	if len(rows) != 1 || rows[0].Title != "Release helper" || rows[0].TerminalID != item.ID {
		t.Fatalf("stored rows = %+v", rows)
	}
	snap := s.sessionsPayloadFrom(t.Context(), session.Inventory{
		Complete: true, Provenance: "test", Sessions: []session.Session{item},
	})
	if len(snap.Sessions) != 1 || snap.Sessions[0].Label != "Release helper" {
		t.Fatalf("fleet label = %+v", snap.Sessions)
	}

	cleared := act(t, s, "title", item.ID, "title-2", `{"title":" \t "}`)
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
	v, _ = nextconfig.Open(s.cfg.Dir).Read()
	if rows := ownSessionTitles(v, time.Now()); len(rows) != 0 {
		t.Fatalf("clear retained %+v", rows)
	}
}

func TestSmartTitleUsesOneReceiptedTurnAndSavesItsAnswer(t *testing.T) {
	item := session.Session{ID: "%43", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "conversation-43", State: session.StateIdle,
		Label: "Before", Rungs: session.LabelRungs{Conversation: "Before"}}
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	s.icons = &icon.Registry{}
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"auto_name_assistant": "claude"}); err != nil {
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
	first := act(t, s, "smart-title", item.ID, "smart-1", `{}`)
	again := act(t, s, "smart-title", item.ID, "smart-1", `{}`)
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
	values, err := nextconfig.Open(s.cfg.Dir).Read()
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
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	runs := 0
	s.nameSession = func(context.Context, string, string) (string, error) {
		runs++
		return "Should not run", nil
	}
	s.firstSessionRequest = func(session.Session) (string, error) { return "", transcript.ErrNotFound }
	if rec := act(t, s, "smart-title", item.ID, "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing receipt = %d %s", rec.Code, rec.Body)
	}
	if rec := act(t, s, "smart-title", item.ID, "smart-empty", `{}`); rec.Code != http.StatusConflict || codeOf(t, rec) != "conversation_empty" {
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
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
	s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
	s.nameSession = func(context.Context, string, string) (string, error) { return "", errors.New("provider unavailable") }
	rec := act(t, s, "smart-title", item.ID, "smart-fail", `{}`)
	if rec.Code != http.StatusBadGateway || codeOf(t, rec) != "naming_failed" {
		t.Fatalf("failure = %d %s", rec.Code, rec.Body)
	}
	if values, err := nextconfig.Open(s.cfg.Dir).Read(); err != nil || values.Exists {
		t.Fatalf("failed naming changed settings: exists=%v err=%v", values.Exists, err)
	}
}

func TestSmartTitleSaysWhenTheAssistantIsOutOfQuota(t *testing.T) {
	item := session.Session{ID: "%46", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "conversation-46", State: session.StateIdle}
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	s.firstSessionRequest = func(session.Session) (string, error) { return "name this", nil }
	s.sessionTailRead = func(session.Session) (transcript.Page, error) { return transcript.Page{}, nil }
	s.nameSession = func(context.Context, string, string) (string, error) {
		return "", fmt.Errorf("%w: exit status 1", planner.ErrOutOfQuota)
	}
	rec := act(t, s, "smart-title", item.ID, "smart-quota", `{}`)
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != "namer_out_of_quota" {
		t.Fatalf("out of quota = %d %s", rec.Code, rec.Body)
	}
}

func TestAnOverlongSessionTitleChangesNothing(t *testing.T) {
	item := session.Session{ID: "%42", Backend: session.BackendTmux, State: session.StateIdle}
	p := &pane{s: item}
	s := paneServer(t, p)
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}

	limit := int(capacity.Default(capacity.SessionTitleCharacters))
	body, _ := json.Marshal(contract.SessionTitleRequest{Title: strings.Repeat("界", limit+1)})
	rec := act(t, s, "title", item.ID, "title-long", string(body))
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != "bad_request" {
		t.Fatalf("overlong: %d %s", rec.Code, rec.Body)
	}
	if v, err := nextconfig.Open(s.cfg.Dir).Read(); err != nil || v.Exists {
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
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
			s.icons = &icon.Registry{}
			if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"auto_name_assistant": "auto"}); err != nil {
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
			rec := act(t, s, "smart-title", item.ID, "smart-auto", `{}`)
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
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
			s.icons = &icon.Registry{}
			if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"auto_name_assistant": choice}); err != nil {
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
			rec := act(t, s, "smart-title", item.ID, "smart-invalid", `{}`)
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
	s := paneServer(t, &pane{s: first})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	now := time.Now()
	if _, err := s.saveSessionTitle(first, "First name", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveSessionTitle(second, "Second name", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveSessionTitle(first, "First renamed", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	v, err := nextconfig.Open(s.cfg.Dir).Read()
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
	if _, err := s.saveSessionTitle(legacy, "Old", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveSessionTitle(legacy, "New", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	v, _ = nextconfig.Open(s.cfg.Dir).Read()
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
	s := paneServer(t, &pane{s: item})
	s.firstSessionRequest = func(session.Session) (string, error) { return "", errors.New("history unavailable") }
	s.nameSession = func(context.Context, string, string) (string, error) {
		t.Fatal("unreadable history spent a naming turn")
		return "", nil
	}
	rec := act(t, s, "smart-title", item.ID, "unreadable-title", `{}`)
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
			s := paneServer(t, &pane{s: item})
			s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
			s.icons = &icon.Registry{}
			if tc.config != "" {
				if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"auto_name_assistant": tc.config}); err != nil {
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
			rec := act(t, s, "smart-title", item.ID, "smart-session-namer", `{}`)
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
