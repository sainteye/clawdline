package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessMachineListUsesTheSingleMachineSnapshotAndItsRowStatus(t *testing.T) {
	item := session.Session{ID: "%41", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateWorking, Label: "Readable title", CWD: "/project",
		Line: "private work detail", ConversationID: "conversation-41", Persona: "product-manager"}
	s := intSessPaneServer(t, &intSessPane{s: item})

	rec := httptest.NewRecorder()
	serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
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

func TestIntSessBothSessionListsShowTheBotDispatcher(t *testing.T) {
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
			s := intSessPaneServer(t, &intSessPane{s: item})

			const projectName, accent = "Draft Editor", "#225588"
			cell := accent
			ProjectIcons(s).SetMirror(func(dir string) (icon.Grid, string, bool) {
				return icon.Grid{Accent: accent, Cells: [][]*string{{&cell}}}, projectName, dir == target
			})
			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			if tc.currentName != "" {
				intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
					rt.Core.LookupDispatchBot = func(context.Context, pa.BotKey) (pa.Bot, error) {
						return pa.Bot{Key: key, Name: tc.currentName, Appearance: current}, nil
					}
				})
			}
			now := time.Now()
			task := brokerstate.Record{
				Protocol:            brokerstate.Protocol,
				ID:                  "e1111111-1111-4111-8111-000000000041",
				Title:               title,
				Assistant:           "codex",
				State:               model.StateBriefed,
				ProjectDir:          target,
				CreatedAt:           now,
				ChildTerminalID:     item.ID,
				ChildConversationID: child,
				ChildBackend:        "tmux",
				RecordOwnership:     brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{Fence: pa.Fence{Key: key}, BotName: tc.recordedName, BotAppearance: tc.recordedLook}},
			}
			if err := s.store.Tasks.Broker.SaveBrokerTaskWithNotice(ctx, ledger.BrokerRow{ID: task.ID, Project: task.ProjectDir,
				Assistant: task.Assistant, State: string(task.State), CreatedAt: now, UpdatedAt: now, Record: task.Encode()}, nil, nil); err != nil {
				t.Fatal(err)
			}
			for _, tcRead := range []struct{ path, labelKey string }{{"/v1/sessions", "label"}, {"/v1/sessions?parts=list", "title"}} {
				rec := httptest.NewRecorder()
				serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, tcRead.path, nil))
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

func TestIntSessBothSessionListsShowTheBotDispatcherForOpenedRoots(t *testing.T) {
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
			s := intSessPaneServer(t, &intSessPane{s: item})

			const projectName, accent = "Draft Editor", "#225588"
			cell := accent
			ProjectIcons(s).SetMirror(func(dir string) (icon.Grid, string, bool) {
				return icon.Grid{Accent: accent, Cells: [][]*string{{&cell}}}, projectName, dir == target
			})
			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			if tc.currentName != "" {
				intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
					rt.Core.LookupDispatchBot = func(context.Context, pa.BotKey) (pa.Bot, error) {
						return pa.Bot{Key: key, Name: tc.currentName, Appearance: current}, nil
					}
				})
			}
			now := started
			appearanceJSON := ""
			if tc.recordedLook != (pa.Appearance{}) {
				appearanceJSON = fmt.Sprintf(`,"bot_appearance":{"shape":%q,"color":%q}`, tc.recordedLook.Shape, tc.recordedLook.Color)
			}
			rawAssignment := fmt.Sprintf(`{"id":"e2222222-2222-4222-8222-000000000042","request_id":"req-42","assistant":"codex","project_dir":%q,"label":%q,"state":"briefed","created_at":%d,"ownership":"independent_root","executor":{"terminal_id":%q,"backend":"tmux","opened_at":%d},"briefed_at":%d,"bot_owner":{"fence":{"key":{"machine_id":%q,"bot_id":%q}},"turn_id":"turn-1","command":{"key":{"machine_id":%q,"bot_id":%q},"operation":"dispatch_work","idempotency_key":"k-1"},"request_hash":"h-1","bot_name":%q%s}}`,
				target, title, now.Unix(), item.ID, now.Unix()-1, now.Unix()+1, key.MachineID, key.BotID, key.MachineID, key.BotID, tc.recordedName, appearanceJSON)
			if err := proposalstore.NewHandover(s.store.DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{
				ID: "e2222222-2222-4222-8222-000000000042", State: model.AssignmentBriefed,
				CreatedAt: now, UpdatedAt: now, Record: json.RawMessage(rawAssignment),
			}, nil); err != nil {
				t.Fatal(err)
			}
			for _, tcRead := range []struct{ path, labelKey string }{{"/v1/sessions", "label"}, {"/v1/sessions?parts=list", "title"}} {
				rec := httptest.NewRecorder()
				serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, tcRead.path, nil))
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

func TestIntSessOwnedACPRootKeepsBotDispatcherAfterRestartOrHistoryLoad(t *testing.T) {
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
			s := intSessPaneServer(t, &intSessPane{s: item})

			key := pa.BotKey{MachineID: "fixture-machine", BotID: "fixture-bot"}
			rawAssignment := fmt.Sprintf(`{"id":"e3333333-3333-4333-8333-000000000001","request_id":"req-acp","assistant":"antigravity","project_dir":%q,"label":%q,"state":"briefed","created_at":%d,"ownership":"independent_root","executor":{"terminal_id":%q,"backend":%q,"opened_at":%d},"briefed_at":%d,"bot_owner":{"fence":{"key":{"machine_id":%q,"bot_id":%q}},"turn_id":"turn-1","command":{"key":{"machine_id":%q,"bot_id":%q},"operation":"dispatch_work","idempotency_key":"k-acp"},"request_hash":"h-acp","bot_name":"Fixture Bot","bot_appearance":{"shape":"hex","color":"#d29ac4"}}}`,
				target, title, tc.openedAt, tc.terminal, string(tc.backend), tc.openedAt, tc.briefedAt, key.MachineID, key.BotID, key.MachineID, key.BotID)
			if err := proposalstore.NewHandover(s.store.DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{
				ID: "e3333333-3333-4333-8333-000000000001", State: model.AssignmentBriefed,
				CreatedAt: time.Unix(tc.openedAt, 0), UpdatedAt: time.Unix(tc.briefedAt, 0),
				Record: json.RawMessage(rawAssignment),
			}, nil); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, "/v1/sessions", nil))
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
func TestIntSessMachineListNamesTheMachineWorkspaceSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	item := session.Session{ID: "%42", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, Label: "Its own title", CWD: projects.MachineWorkspace(dir)}
	s := intSessNewAt(t, dir)
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{&intSessPane{s: item}}})
	rec := httptest.NewRecorder()
	serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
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

func TestIntSessFreshMachineListReadsAfterTheRequestInsteadOfTheHeldSnapshot(t *testing.T) {
	p := &intSessPane{s: session.Session{ID: "%41", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateIdle, Label: "Before"}}
	s := intSessPaneServer(t, p)
	var scans atomic.Int32
	intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
		read := rt.Core.SessionTasks
		rt.Core.SessionTasks = func(ctx context.Context, ids []string) ([]brokerstate.Record, []outboxsvc.Unreadable, error) {
			scans.Add(1)
			return read(ctx, ids)
		}
	})
	read := func(path string) {
		t.Helper()
		rec := httptest.NewRecorder()
		serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("machine list: %d %s", rec.Code, rec.Body)
		}
	}
	read("/v1/sessions?parts=list")
	builds := scans.Load()
	read("/v1/sessions?parts=list")
	if got := scans.Load(); got != builds {
		t.Fatalf("ordinary list rebuilt the held snapshot: %d -> %d", builds, got)
	}
	read("/v1/sessions?parts=list&fresh=1")
	if got := scans.Load(); got != builds+1 {
		t.Fatalf("fresh list did not start a new build: %d -> %d", builds, got)
	}
}
