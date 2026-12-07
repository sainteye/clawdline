package projectassistants

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRosterListAndSSECarryRegisteredProjectLabels(t *testing.T) {
	f := newRosterHTTPFixture(t, nil, nil)
	source := pa.SourceStatus{MachineID: "machine", State: pa.SourceOnline, Access: pa.Interactive, Readable: true, Writable: true, Fresh: true}
	personalScope := pa.PersonalScope(pa.ProjectSelection{MachineID: "machine", ProjectID: "bot-workspace-" + strings.Repeat("c", 64)})
	unknownScope := pa.ProjectScope{MachineID: "machine", ProjectID: "missing-id", CanonicalID: "missing", Kind: pa.RepositoryProject}
	f.projects.extra = map[string]pa.ProjectScope{personalScope.ProjectID: personalScope, unknownScope.ProjectID: unknownScope}
	labels := map[string]string{"project": "Registered Alpha", personalScope.ProjectID: "Must Not Apply"}
	var requested [][]string
	handler := newProjectAssistantHTTP(projectAssistantHTTPOptions{
		Service:   f.service,
		MachineID: "machine",
		Status:    func(context.Context) (pa.SourceStatus, error) { return source, nil },
		ProjectLabels: func(ids []string) map[string]string {
			cp := append([]string(nil), ids...)
			slices.Sort(cp)
			requested = append(requested, cp)
			return labels
		},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	now := time.Now().UTC()
	seedScoped := func(id string, scope pa.ProjectScope) {
		t.Helper()
		b := pa.Bot{Key: pa.BotKey{MachineID: "machine", BotID: id}, Project: scope, ConversationID: "chat/" + id, Name: "Bot " + id, Appearance: pa.Appearance{Shape: pa.Blob, Color: pa.EntryColor}, Agent: pa.ClaudeCode, PermissionPolicy: pa.Ask, Instructions: pa.InstructionSnapshot{Revision: 1, Text: "Synthetic"}, Version: 1, CreatedAt: now, UpdatedAt: now}
		c := pa.Conversation{Key: b.Key, ID: b.ConversationID, Version: 1, MemoryRevision: 1}
		if _, err := f.store.Commit(context.Background(), app.Mutation{Command: pa.Command{Key: b.Key, Operation: pa.CreateOperation, IdempotencyKey: "create/" + id, ContentHash: strings.Repeat("b", 64)}, Bot: &b, Conversation: &c, Receipt: pa.Receipt{ID: "create/" + id, State: pa.EffectDelivered}}); err != nil {
			t.Fatal(err)
		}
	}
	seedScoped("reg-bot", f.scope)
	seedScoped("personal-bot", personalScope)
	seedScoped("unknown-bot", unknownScope)

	assertLabels := func(kind string, got map[string]string) {
		t.Helper()
		if v, ok := got["reg-bot"]; !ok || v != "Registered Alpha" {
			t.Fatalf("%s reg-bot missing or wrong label: ok=%v value=%q (%+v)", kind, ok, v, got)
		}
		if v, ok := got["personal-bot"]; !ok || v != "" {
			t.Fatalf("%s personal-bot missing or unexpected label: ok=%v value=%q (%+v)", kind, ok, v, got)
		}
		if v, ok := got["unknown-bot"]; !ok || v != "" {
			t.Fatalf("%s unknown-bot missing or unexpected label: ok=%v value=%q (%+v)", kind, ok, v, got)
		}
	}

	resp, err := srv.Client().Get(srv.URL + "/v1/project-assistants?machine_id=machine&query=&cursor=&page_size=20")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list contract.ProjectAssistantListResponse
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	gotList := map[string]string{}
	for _, item := range list.Items {
		gotList[item.Bot.Key.BotID] = item.ProjectLabel
	}
	assertLabels("list", gotList)

	sseResp, err := srv.Client().Get(srv.URL + "/v1/project-assistants/roster-events?machine_id=machine&cursor=&project_id=")
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(sseResp.Body)
		t.Fatalf("SSE status %d: %s", sseResp.StatusCode, body)
	}
	buf := bufio.NewReader(sseResp.Body)
	readWireFrame := func() contract.ProjectAssistantRosterFrame {
		t.Helper()
		var data string
		for {
			line, err := buf.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(line, "data: ") {
				data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			}
			if line == "\n" && data != "" {
				var frame contract.ProjectAssistantRosterFrame
				if err := json.Unmarshal([]byte(data), &frame); err != nil {
					t.Fatal(err)
				}
				return frame
			}
		}
	}
	_ = readWireFrame() // hello
	snap := readWireFrame()
	gotSSE := map[string]string{}
	for _, ch := range snap.Changes {
		if ch.Summary != nil {
			gotSSE[ch.Key.BotID] = ch.Summary.ProjectLabel
		}
	}
	assertLabels("SSE", gotSSE)

	// Only distinct non-personal Project IDs are requested (never personal workspace IDs).
	wantIDs := []string{"missing-id", "project"}
	if len(requested) != 2 || !slices.Equal(requested[0], wantIDs) || !slices.Equal(requested[1], wantIDs) {
		t.Fatalf("unexpected requested project IDs: %+v", requested)
	}

	// Tombstone-only SSE frames must not look up Project labels at all.
	h := &projectAssistantHTTP{options: projectAssistantHTTPOptions{ProjectLabels: func([]string) map[string]string {
		t.Fatal("tombstone frame should not query ProjectLabels")
		return nil
	}}}
	if _, err := h.wireRosterFrame(pa.RosterFrame{Type: "changes", SourceEpoch: "e", Cursor: "c", Changes: []pa.RosterChange{{Key: pa.BotKey{MachineID: "machine", BotID: "gone"}, Revision: 2, Removed: true}}}); err != nil {
		t.Fatal(err)
	}
}
