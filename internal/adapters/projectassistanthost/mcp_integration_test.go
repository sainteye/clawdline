package projectassistanthost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	acp "github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// This peer is a Go subprocess, not an installed vendor adapter. It follows
// the actual session MCP descriptor over loopback and has no daemon token,
// native login, model, or direct access to the host's actor-signing functions.
func TestHostOwnedMCPPeer(t *testing.T) {
	if os.Getenv("CLAWDLINE_HOST_MCP_PEER") != "1" {
		return
	}
	failPeer := func(code int, detail string) {
		if path := os.Getenv("CLAWDLINE_TEST_MCP_ERROR"); path != "" {
			_ = os.WriteFile(path, []byte(fmt.Sprintf("%d: %s", code, detail)), 0600)
		}
		os.Exit(code)
	}
	write := func(id json.RawMessage, result any) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	leadDispatch := os.Getenv("CLAWDLINE_TEST_LEAD_DISPATCH") == "1"
	personaDispatch := os.Getenv("CLAWDLINE_TEST_PERSONA_DISPATCH") == "1"
	var endpoint, authorization string
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	request := func(method string, id any, params any) []byte {
		v := map[string]any{"jsonrpc": "2.0", "method": method}
		if id != nil {
			v["id"] = id
		}
		if params != nil {
			v["params"] = params
		}
		body, _ := json.Marshal(v)
		r, e := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(string(body)))
		if e != nil {
			failPeer(11, fmt.Sprint(e))
		}
		r.Header.Set("Authorization", authorization)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("MCP-Protocol-Version", "2025-06-18")
		response, e := client.Do(r)
		if e != nil {
			failPeer(12, fmt.Sprint(e))
		}
		b, e := io.ReadAll(response.Body)
		response.Body.Close()
		if e != nil || response.StatusCode >= 400 {
			failPeer(13, fmt.Sprintf("%s %d: %s %v", method, response.StatusCode, b, e))
		}
		return b
	}
	call := func(name string, args any) []byte {
		return request("tools/call", "rpc-transport-only", map[string]any{"name": name, "arguments": args})
	}
	check := func(b []byte, wantError bool) {
		var v struct {
			Result struct {
				IsError bool `json:"isError"`
			}
			Error json.RawMessage
		}
		if json.Unmarshal(b, &v) != nil || len(v.Error) != 0 || v.Result.IsError != wantError {
			failPeer(14, string(b))
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var f struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
		}
		if json.Unmarshal(scan.Bytes(), &f) != nil {
			failPeer(15, "invalid ACP frame")
		}
		switch f.Method {
		case "initialize":
			write(f.ID, map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "@agentclientprotocol/codex-acp", "version": "scripted"}, "agentCapabilities": map[string]any{"loadSession": true, "mcpCapabilities": map[string]bool{"http": true}, "sessionCapabilities": map[string]any{"systemPrompt": map[string]any{}}}})
		case "session/new":
			var p struct {
				MCPServers []struct {
					Type, Name, URL string
					Headers         []struct{ Name, Value string }
				} `json:"mcpServers"`
				SystemPrompt struct{ Content []struct{ Text string } } `json:"systemPrompt"`
			}
			if json.Unmarshal(f.Params, &p) != nil || len(p.MCPServers) != 1 || len(p.MCPServers[0].Headers) != 1 || p.MCPServers[0].Type != "http" || len(p.SystemPrompt.Content) != 1 || !strings.HasPrefix(p.SystemPrompt.Content[0].Text, "Agent profile:") {
				failPeer(16, "missing owned MCP descriptor")
			}
			prompt := p.SystemPrompt.Content[0].Text
			if leadDispatch && !strings.Contains(prompt, "delegate work to a named Project") || !leadDispatch && !strings.HasSuffix(prompt, "\nRead only") {
				failPeer(16, "missing the captured Bot instructions")
			}
			endpoint, authorization = p.MCPServers[0].URL, p.MCPServers[0].Headers[0].Value
			write(f.ID, map[string]string{"sessionId": "owned-go-peer"})
		case "session/prompt":
			request("initialize", 1, map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "owned-go-peer", "version": "1"}})
			request("notifications/initialized", nil, nil)
			if os.Getenv("CLAWDLINE_SERVER_ONLY") == "1" {
				runSourceServerMCPPeer(request, call, check)
				write(f.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if os.Getenv("CLAWDLINE_REACTION_ONLY") == "1" {
				check(call("react", map[string]any{"emoji": "👍"}), false)
				check(call("react", map[string]any{"emoji": "🎉"}), false)
				check(call("react", map[string]any{"emoji": "ok"}), true)
				check(call("react", map[string]any{"emoji": "👍", "actor": "foreign"}), true)
				check(call("react", map[string]any{"emoji": "👍", "message_id": "foreign"}), true)
				write(f.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			message := map[string]any{"idempotency_key": "native-visible", "text": "One explicit MCP reply."}
			check(call("send_message", message), false)
			check(call("send_message", message), false)
			message["text"] = "Conflicting text"
			check(call("send_message", message), true)
			work := map[string]any{"idempotency_key": "native-work", "title": "保留工作樹的驗收紀錄", "brief": "Change only a.go in its isolated worktree.", "claims": []string{"a.go"}}
			work["project"] = "fixture-repository"
			if leadDispatch {
				runLeadCharterMCPPeer(request("tools/list", 2, nil), call, check, failPeer)
				runLeadProjectMemoryMCPPeer(request("tools/list", 2, nil), call, check, failPeer)
				work["brief"] = "Inspect the repository. Make no changes."
				work["claims"] = []string{}
			} else {
				if strings.Contains(string(request("tools/list", 2, nil)), `"name":"manage_project_charter"`) {
					failPeer(20, "a Project Bot was offered the direct charter tool")
				}
				refused := call("manage_project_charter", map[string]any{"action": "save_text", "project": "fixture-repository", "base_version": 0, "text": "Unauthorized."})
				check(refused, true)
				if !strings.Contains(string(refused), string(pa.ScopeDenied)) {
					failPeer(20, string(refused))
				}
				if strings.Contains(string(request("tools/list", 2, nil)), `"name":"manage_project_memory"`) {
					failPeer(20, "a Project Bot was offered the shared memory tool")
				}
				refused = call("manage_project_memory", map[string]any{"action": "forget", "project": "fixture-repository", "name": "stale-rule"})
				check(refused, true)
				if !strings.Contains(string(refused), string(pa.ScopeDenied)) {
					failPeer(20, string(refused))
				}
				// Another Bot waits on a permission card; the host declines it.
				declined := call("dispatch_work", work)
				check(declined, true)
				if !strings.Contains(string(declined), string(pa.Declined)) {
					failPeer(17, string(declined))
				}
				delete(work, "project")
			}
			if personaDispatch {
				unknown := map[string]any{"idempotency_key": "native-work-unknown-persona", "title": "保留工作樹的驗收紀錄", "brief": work["brief"], "claims": work["claims"], "persona": "no-such-persona"}
				refused := call("dispatch_work", unknown)
				check(refused, true)
				if !strings.Contains(string(refused), `\"field\":\"persona\"`) || !strings.Contains(string(refused), `\"performance\"`) {
					failPeer(17, "unknown persona refusal lacks the built-in list: "+string(refused))
				}
				work["persona"] = "performance"
				accepted := call("dispatch_work", work)
				check(accepted, false)
				if !strings.Contains(string(accepted), `\"persona\":\"performance\"`) {
					failPeer(18, "dispatch receipt lacks its persona: "+string(accepted))
				}
				work["persona"] = "architect"
				conflict := call("dispatch_work", work)
				check(conflict, true)
				if !strings.Contains(string(conflict), string(pa.IdempotencyConflict)) {
					failPeer(19, "a changed persona under one key was not a conflict: "+string(conflict))
				}
				write(f.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			check(call("dispatch_work", work), false)
			// A same-key resend recovers the accepted task instead of opening
			// a second one, and the key alone finds its receipt.
			check(call("dispatch_work", work), false)
			check(call("work_status", map[string]any{"idempotency_key": "native-work"}), false)
			check(call("work_status", map[string]any{"idempotency_key": "never-dispatched"}), true)
			write(f.ID, map[string]string{"stopReason": "end_turn"})
		}
	}
	os.Exit(0)
}

func runLeadCharterMCPPeer(list []byte, call func(string, any) []byte, check func([]byte, bool), fail func(int, string)) {
	if !strings.Contains(string(list), `"name":"manage_project_charter"`) {
		fail(20, "direct charter tool missing for the lead")
	}
	do := func(args map[string]any, want string, wantError bool) []byte {
		args["project"] = "fixture-repository"
		raw := call("manage_project_charter", args)
		check(raw, wantError)
		if !strings.Contains(string(raw), want) {
			fail(21, string(raw))
		}
		return raw
	}
	raw := do(map[string]any{"action": "read"}, `\"version\":2`, false)
	var envelope struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	var snapshot app.LeadCharterResult
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Result.Content) != 1 ||
		json.Unmarshal([]byte(envelope.Result.Content[0].Text), &snapshot) != nil ||
		snapshot.ProjectID != "project" || len(snapshot.Playbooks) != 1 || snapshot.Playbooks[0].Title != "Review" {
		fail(21, string(raw))
		return
	}
	do(map[string]any{"action": "read", "playbook_id": snapshot.Playbooks[0].ID}, "Read the diff.", false)
	textSave := map[string]any{"action": "save_text", "base_version": 2, "text": "Review before merging.", "reason": "Record the review rule."}
	do(textSave, `\"version\":3`, false)
	do(textSave, `\"version\":3`, false)
	workflowSave := map[string]any{"action": "save_workflow", "base_version": 2, "workflow": hostWorkflow("")}
	do(workflowSave, string(pa.StaleVersion), true)
	workflowSave["base_version"] = 3
	workflowSave["workflow"] = hostWorkflow("missing-bot")
	do(workflowSave, "workflow_state_bot:build", true)
	workflowSave["workflow"] = hostWorkflow("")
	do(workflowSave, `\"version\":4`, false)
	do(map[string]any{"action": "save_playbook", "base_version": 4, "playbook_id": snapshot.Playbooks[0].ID, "title": "Review steps", "text": "Read the diff and run tests."}, `\"version\":5`, false)
	// The proposal seeded by the parent test is pending until the Lead dismisses it.
	seededCharterProposal := os.Getenv("CLAWDLINE_TEST_CHARTER_PROPOSAL")
	do(map[string]any{"action": "list_proposals"}, `\"summary\":\"Outdated draft\"`, false)
	do(map[string]any{"action": "dismiss_proposal", "proposal_id": "nope"}, string(pa.NotFound), true)
	dismissed := do(map[string]any{"action": "dismiss_proposal", "proposal_id": seededCharterProposal}, `\"state\":\"dismissed\"`, false)
	if !strings.Contains(string(dismissed), `\"proposals\":[]`) {
		fail(21, "the dismissed proposal is still pending: "+string(dismissed))
	}
	do(map[string]any{"action": "dismiss_proposal", "proposal_id": seededCharterProposal}, string(pa.NotFound), true)
}

// runLeadProjectMemoryMCPPeer changes the shared memory the parent test
// seeded: stale-rule resident, qa-note in group qa.
func runLeadProjectMemoryMCPPeer(list []byte, call func(string, any) []byte, check func([]byte, bool), fail func(int, string)) {
	if !strings.Contains(string(list), `"name":"manage_project_memory"`) {
		fail(22, "shared memory tool missing for the lead")
	}
	do := func(args map[string]any, want string, wantError bool) []byte {
		args["project"] = "fixture-repository"
		raw := call("manage_project_memory", args)
		check(raw, wantError)
		if !strings.Contains(string(raw), want) {
			fail(23, fmt.Sprint(args, " => ", string(raw)))
		}
		return raw
	}
	index := do(map[string]any{"action": "list"}, `\"name\":\"stale-rule\"`, false)
	if !strings.Contains(string(index), `\"slug\":\"qa\"`) || strings.Contains(string(index), "qa-note") {
		fail(23, "the index is not resident entries and groups: "+string(index))
	}
	do(map[string]any{"action": "list", "group": "qa"}, `\"name\":\"qa-note\"`, false)
	do(map[string]any{"action": "list", "group": "nope"}, "memory_group", true)
	do(map[string]any{"action": "list", "query": "Session 外"}, `\"name\":\"stale-rule\"`, false)
	do(map[string]any{"action": "show", "name": "stale-rule"}, "Session 外", false)
	do(map[string]any{"action": "show", "name": "Bad Name"}, "memory_entry", true)
	edit := map[string]any{"action": "update", "name": "stale-rule", "description": "Bots implement in their own turn."}
	do(edit, `\"state\":\"updated\"`, false)
	edit["name"] = "stale-rule"
	do(edit, `\"state\":\"unchanged\"`, false)
	added := map[string]any{"action": "add", "name": "new-rule", "description": "A rule.", "type": "feedback", "body": "Follow the charter."}
	do(added, `\"state\":\"created\"`, false)
	added["body"] = "Something else."
	do(added, string(pa.IdempotencyConflict), true)
	do(map[string]any{"action": "add", "name": "bad", "description": "Two\nlines", "type": "user", "body": "x"}, "memory_entry", true)
	do(map[string]any{"action": "update", "name": "missing-rule", "body": "x"}, string(pa.NotFound), true)
	do(map[string]any{"action": "forget", "name": "qa-note"}, `\"state\":\"forgotten\"`, false)
	do(map[string]any{"action": "forget", "name": "qa-note"}, string(pa.NotFound), true)
	do(map[string]any{"action": "forget", "name": "qa-note", "body": "x"}, "project_memory_arguments", true)
}

type leadDispatchResolver struct {
	fixtureResolver
	personal string
}

func (r leadDispatchResolver) Resolve(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	if pa.IsPersonalWorkspaceID(q.ProjectID) {
		return pa.ProjectResolution{Scope: pa.PersonalScope(q), Directory: r.personal, Current: true, Available: true}, nil
	}
	if q.ProjectID != r.f.scope.ProjectID {
		return pa.ProjectResolution{}, failure(pa.NotFound, "project")
	}
	return r.fixtureResolver.Resolve(ctx, q)
}

func (r leadDispatchResolver) ProvisionPersonalWorkspace(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	return r.Resolve(ctx, q)
}

func (r leadDispatchResolver) ResolveTeamFolder(ctx context.Context, machine, folder string) (pa.ProjectResolution, error) {
	if folder != "fixture-repository" {
		return pa.ProjectResolution{}, failure(pa.NotFound, "project")
	}
	return r.Resolve(ctx, pa.ProjectSelection{MachineID: machine, ProjectID: r.f.scope.ProjectID})
}

func TestOwnedMCPReachesRealStoreBrokerAndDurableChatWithoutRegistration(t *testing.T) {
	t.Run("own repository", func(t *testing.T) { runOwnedMCPWork(t, false) })
	t.Run("lead dispatch from personal workspace", func(t *testing.T) { runOwnedMCPWork(t, true) })
}

// A Bot that names a persona gets a work Session launched with it; the broker,
// not the MCP layer, decides which ids exist.
func TestOwnedMCPDispatchStartsTheNamedPersona(t *testing.T) {
	runOwnedMCPWorkWith(t, false, "performance")
}

func runOwnedMCPWork(t *testing.T, lead bool) { runOwnedMCPWorkWith(t, lead, "") }

func runOwnedMCPWorkWith(t *testing.T, lead bool, wantPersona string) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows native supervisor unavailable")
	}
	f := newHostFixture(t)
	f.o.Limits.PromptTimeout = 15 * time.Second
	peerError := filepath.Join(t.TempDir(), "mcp-error")
	env := []string{"CLAWDLINE_HOST_MCP_PEER=1", "GORACE=atexit_sleep_ms=0", "CLAWDLINE_TEST_MCP_ERROR=" + peerError}
	resolver := leadDispatchResolver{fixtureResolver: fixtureResolver{f}}
	f.o.Projects = resolver
	if lead {
		resolver.personal = t.TempDir()
		f.o.Projects = resolver
		f.o.Lead.DefaultAgent = func(time.Time) pa.Agent { return pa.Codex }
		f.o.Lead.TimeZone = "UTC"
		env = append(env, "CLAWDLINE_TEST_LEAD_DISPATCH=1")
	}
	if wantPersona != "" {
		env = append(env, "CLAWDLINE_TEST_PERSONA_DISPATCH=1")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.o.Provider = func() (app.Provider, error) {
		return acp.NewProvider(acp.ProviderOptions{Configurations: map[pa.Agent]acp.Configuration{pa.Codex: {Executable: executable, Arguments: []string{"-test.run=^TestHostOwnedMCPPeer$"}, Environment: env}}, Limits: acp.Limits{RPCPending: 8, Notifications: 32, FrameBytes: 1 << 20, CaptureBytes: 1 << 20, StderrBytes: 1024, OwnedDescendants: 64, WriteTimeout: time.Second, CleanupTimeout: f.o.Limits.CleanupTimeout, RPCTimeout: 10 * time.Second, DescendantPoll: 10 * time.Millisecond}, Verify: func(_ context.Context, b pa.Bot, _ acp.Configuration) (pa.Capabilities, error) {
			return pa.Capabilities{Key: b.Key, Project: b.Project, Agent: b.Agent, CLIVersion: "scripted", AdapterVersion: "scripted", Evidence: "Go peer only; no vendor admission", ReadOnlyEnforced: true, NativeMemory: pa.NativeMemoryDisabled, NativeMemoryVerified: true, SendMessage: true}, nil
		}})
	}
	shared := memory.New(t.TempDir())
	memoryKey, ok := memory.KeyFor(f.repo)
	if !ok {
		t.Fatal("the fixture repository has no memory key")
	}
	if _, err := shared.SetGroup(memoryKey, "qa", "Read before testing."); err != nil {
		t.Fatal(err)
	}
	for _, e := range []memory.Entry{
		{Name: "stale-rule", Description: "Bots open a Session to implement.", Type: memory.Type("project"), Body: "Implement in a Session 外 the Bot turn."},
		{Name: "qa-note", Description: "QA note.", Type: memory.Type("reference"), Group: "qa", Body: "Run the suite."},
	} {
		if _, err := shared.Add(memoryKey, e); err != nil {
			t.Fatal(err)
		}
	}
	f.o.ProjectMemory.SharedProjectMemory = shared
	f.start(t)
	f.enable(t)
	var b pa.Bot
	if lead {
		b, err = f.h.store.Bot(context.Background(), pa.BotKey{MachineID: f.o.MachineID, BotID: "default-lead"})
		if err != nil || !b.Lead || b.Project.Kind != pa.PersonalWorkspace {
			t.Fatalf("expected the actual lead in a personal workspace: %+v %v", b, err)
		}
	} else {
		b = f.create(t, "native-mcp-bot")
	}
	if lead {
		member := f.create(t, "reviewer")
		saveFixtureCharter(t, f, f.scope, 0, "Ask before deploying.")
		_, err = charterStore(f.h).SaveCharterPlaybook(t.Context(), featurestore.CharterPlaybookWrite{
			MachineID: f.scope.MachineID, ProjectID: f.scope.ProjectID, ExpectedVersion: 1,
			Playbook:       pa.CharterPlaybook{Title: "Review", Text: "Read the diff.", BotIDs: []string{member.Key.BotID}},
			IdempotencyKey: "review", At: time.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		proposal, err := charterStore(f.h).ProposeCharter(t.Context(), f.scope.MachineID, pa.CharterProposal{ProjectID: f.scope.ProjectID, BaseVersion: 2,
			Text: "Old draft.", Summary: "Outdated draft", BotID: member.Key.BotID, TurnID: "seed", CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		env = append(env, "CLAWDLINE_TEST_CHARTER_PROPOSAL="+proposal.ID)
	}
	// This peer has one prompt. Review turns are covered by the work review tests.
	setWorkReview(t, f, b.Key, "off")
	if _, err = f.send(t, b, "one"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var link pa.WorkLink
	asked := 0
	for {
		x, e := f.h.store.Export(context.Background(), b.Key)
		if e != nil {
			t.Fatal(e)
		}
		if len(x.WorkLinks) == 1 && x.Conversation.ActiveTurnID == "" {
			link = x.WorkLinks[0]
			break
		}
		if detail, err := os.ReadFile(peerError); err == nil {
			t.Fatalf("unexpected MCP tool response: %s", detail)
		}
		for _, card := range x.Permissions {
			if !strings.HasPrefix(card.ID, app.DispatchPermissionPrefix) || card.State != pa.PermissionPending {
				continue
			}
			if lead {
				t.Fatalf("the lead was asked: %+v", card)
			}
			s, e := f.h.Service()
			if e != nil {
				t.Fatal(e)
			}
			if _, e = s.Answer(context.Background(), pa.Command{Key: b.Key, Operation: pa.AnswerOperation, IdempotencyKey: "decline-" + card.ID}, pa.PermissionAnswer{Fence: card.Fence, TurnID: card.TurnID, OfferID: card.ID, OptionID: dispatchDecline}); e != nil {
				t.Fatal(e)
			}
			asked++
		}
		if time.Now().After(deadline) {
			t.Fatalf("native MCP did not finish: turns=%+v work=%+v usage=%+v", x.Turns, x.WorkLinks, f.h.Usage())
		}
		time.Sleep(time.Millisecond)
	}
	if lead {
		current, err := charterStore(f.h).Charter(t.Context(), f.scope.MachineID, f.scope.ProjectID)
		workflow := hostWorkflow("")
		if err != nil || current.Version != 5 || current.Author != pa.CharterByPerson ||
			current.Text != "Review before merging." || !pa.SameWorkflow(current.Workflow, &workflow) ||
			len(current.Playbooks) != 1 || current.Playbooks[0].Title != "Review steps" ||
			current.Playbooks[0].Text != "Read the diff and run tests." || len(current.Playbooks[0].BotIDs) != 1 ||
			current.Playbooks[0].BotIDs[0] != "reviewer" {
			t.Fatalf("direct charter changes were not saved together: %+v, %v", current, err)
		}
		proposals, err := charterStore(f.h).CharterProposals(t.Context(), f.scope.MachineID, f.scope.ProjectID)
		if err != nil || len(proposals) != 0 {
			t.Fatalf("direct charter changes created proposals: %+v, %v", proposals, err)
		}
		edited, err := shared.Get(memoryKey, "stale-rule")
		if err != nil || edited.Description != "Bots implement in their own turn." || strings.TrimSpace(edited.Body) != "Implement in a Session 外 the Bot turn." || edited.Type != "project" {
			t.Fatalf("the Lead's update did not keep the unnamed fields: %+v, %v", edited, err)
		}
		if added, err := shared.Get(memoryKey, "new-rule"); err != nil || strings.TrimSpace(added.Body) != "Follow the charter." {
			t.Fatalf("the Lead's added entry: %+v, %v", added, err)
		}
		if _, err := shared.Get(memoryKey, "qa-note"); !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("the Lead's forgotten entry is still there: %v", err)
		}
	} else if entries, err := shared.List(memoryKey); err != nil || len(entries) != 2 {
		t.Fatalf("a Project Bot changed the shared memory: %+v, %v", entries, err)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)
	if f.launcher.calls.Load() != 1 {
		t.Fatal("native work replayed", f.launcher.calls.Load())
	}
	if lead && asked != 0 || !lead && asked != 1 {
		t.Fatalf("dispatch cards answered = %d, lead = %v", asked, lead)
	}
	ctx := context.Background()
	r, _, err := f.rawBroker.Ledger.Record(ctx, link.TaskID)
	if err != nil || r.Worktree == nil || r.Worktree.Path == f.repo {
		t.Fatal("isolated broker work missing", r, err)
	}
	if r.Title != "保留工作樹的驗收紀錄" {
		t.Fatalf("worker Session title = %q", r.Title)
	}
	launched, _ := f.launcher.command.Load().(string)
	if r.Persona != wantPersona || r.AssistantOwner == nil || r.AssistantOwner.Persona != wantPersona {
		t.Fatalf("work Session persona = %q (owner %+v), want %q; launch: %s", r.Persona, r.AssistantOwner, wantPersona, launched)
	}
	if wantPersona != "" && !strings.Contains(launched, wantPersona) {
		t.Fatalf("the launched work Session does not carry persona %q: %s", wantPersona, launched)
	}
	if r.ProjectDir != f.repo || r.Worktree.Repository != f.repo || r.AssistantOwner == nil || r.AssistantOwner.Fence.Project != b.Project {
		t.Fatalf("the target worktree and the source chat must each retain their Project: %+v", r)
	}
	if lead {
		if r.AssistantOwner.TargetProject != f.scope || len(r.Claims) != 0 {
			t.Fatalf("expected a claimless investigation in the target repository: %+v", r)
		}
	} else {
		if err = os.WriteFile(filepath.Join(r.Worktree.Path, "a.go"), []byte("package a\n// MCP fixture delivery\n"), 0600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, r.Worktree.Path, "add", "a.go")
		fixtureGit(t, r.Worktree.Path, "commit", "-q", "-m", "Deliver one isolated MCP fixture change")
	}
	if _, err = f.rawBroker.Dispatch.Settle(ctx, r.ID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "One durable MCP work result."}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.h.RecoverWork(ctx, b.Key, r.ID, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.h.RecoverWork(ctx, b.Key, r.ID, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = f.h.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = f.h.RecoverWork(ctx, b.Key, r.ID, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	x, err := f.h.store.Export(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	var messages, results int
	for _, m := range x.Messages {
		switch m.Kind {
		case pa.AssistantMessage:
			messages++
			if m.Text != "One explicit MCP reply." {
				t.Fatal(m)
			}
		case pa.WorkMessage:
			results++
			summary, closeText, ok := strings.Cut(m.Text, "\n\n")
			if summary != "One durable MCP work result." || !ok || !strings.HasPrefix(closeText, "Close decision: not stated (kept until dispatcher decides).") {
				t.Fatal(m)
			}
		}
	}
	if messages != 1 || results != 1 || len(x.WorkLinks) != 1 || f.launcher.calls.Load() != 1 {
		t.Fatal("durable native MCP projection duplicated", messages, results, len(x.WorkLinks), f.launcher.calls.Load())
	}
	found := false
	for _, receipt := range x.Receipts {
		if receipt.Command.IdempotencyKey == "native-work" {
			found = true
			if receipt.State != pa.EffectUnknown {
				t.Fatal("dispatch effect uncertainty erased", receipt)
			}
		}
	}
	if !found {
		t.Fatal("native dispatch receipt missing")
	}
	fmt.Println("Owned Go ACP peer -> HTTP MCP -> Host -> real SQLite/Broker -> isolated worktree -> one durable chat result; vendor/model requests: 0")
}
