package cloudops

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type projectAssistantRouter func(context.Context, LocalRequest) (LocalResponse, error)

func projectAssistantOperationCases() []operationCase {
	digest := sha256.Sum256([]byte("picture"))
	id := hex.EncodeToString(digest[:])
	key := map[string]any{"machine_id": "mac-01", "bot_id": "bot"}
	project := map[string]any{"machine_id": "mac-01", "project_id": "project", "canonical_id": "canonical", "kind": "repository"}
	fence := map[string]any{"key": key, "project": project, "conversation_id": "chat", "binding_id": "binding", "generation": 1}
	appearance := map[string]any{"shape": "blob", "color": "#e39567"}
	rows := []struct {
		word, method, suffix string
		fields               map[string]any
		query                map[string]string
	}{
		{"status", "GET", "/status", nil, nil},
		{"routines", "GET", "/bot/routines", map[string]any{"key": key, "project": project, "conversation_id": "chat", "cursor": "", "page_size": 100}, map[string]string{"machine_id": "mac-01", "project_id": "project", "canonical_id": "canonical", "kind": "repository", "conversation_id": "chat", "cursor": "", "page_size": "100"}},
		{"routine-preview", "GET", "/bot/routines/preview", map[string]any{"key": key, "project": project, "conversation_id": "chat", "expression": "17 9 * * 1-5", "time_zone": "Asia/Taipei"}, map[string]string{"machine_id": "mac-01", "project_id": "project", "canonical_id": "canonical", "kind": "repository", "conversation_id": "chat", "expression": "17 9 * * 1-5", "time_zone": "Asia/Taipei"}},
		{"routine-runs", "GET", "/bot/routines/routine/runs", map[string]any{"key": key, "project": project, "conversation_id": "chat", "routine_id": "routine", "cursor": "", "page_size": 100}, map[string]string{"machine_id": "mac-01", "project_id": "project", "canonical_id": "canonical", "kind": "repository", "conversation_id": "chat", "cursor": "", "page_size": "100"}},
		{"routine-save", "POST", "/bot/routines", map[string]any{"fence": fence, "id": "routine", "expected_revision": 1, "name": "Synthetic routine", "instruction": "Review a synthetic change", "triggers": []any{map[string]any{"type": "interval", "seconds": 3600, "at": 0, "expression": "", "timeZone": ""}}, "timeout_seconds": 3600, "enabled": true}, nil},
		{"routine-enabled", "POST", "/bot/routines/routine/enabled", map[string]any{"fence": fence, "id": "routine", "expected_revision": 1, "enabled": false}, nil},
		{"routine-delete", "DELETE", "/bot/routines/routine", map[string]any{"fence": fence, "id": "routine", "expected_revision": 1}, nil},
		{"routine-test", "POST", "/bot/routines/routine/runs", map[string]any{"fence": fence, "id": "routine", "expected_revision": 1}, nil},
		{"routine-hook", "POST", "/bot/routines/routine/hook", map[string]any{"fence": fence, "id": "routine", "expected_revision": 1, "rotate": true}, nil},
		{"input", "GET", "/bot/input", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "message_id": "message", "id": "11111111-1111-4111-8111-111111111111", "offset": 0}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "message_id": "message", "id": "11111111-1111-4111-8111-111111111111", "offset": "0"}},
		{"upload", "POST", "/bot/upload", map[string]any{"fence": fence, "file": map[string]any{"id": "11111111-1111-4111-8111-111111111111", "name": "empty", "bytes": 0, "sha256": strings.Repeat("a", 64)}, "offset": 0, "data": "", "done": true}, nil},
		{"send-files", "POST", "/bot/messages", map[string]any{"fence": fence, "text": "", "quote_message_id": "", "upload_ids": []any{"11111111-1111-4111-8111-111111111111"}}, nil},
		{"rename-artifact", "POST", "/bot/artifacts/artifact/rename", map[string]any{"fence": fence, "artifact_id": "artifact", "expected_output_id": "publication", "expected_version": 1, "title": "New title"}, nil},
		{"library-prune", "POST", "/bot/library/prune", map[string]any{"older_than_days": 30, "dry_run": true}, nil},
		{"library-usage", "GET", "/bot/library/usage", map[string]any{"machine_id": "mac-01", "bot_id": "bot"}, map[string]string{"machine_id": "mac-01"}},
		{"output", "GET", "/bot/output", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "message_id": "message", "id": "file", "artifact_id": "", "offset": 0}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "message_id": "message", "id": "file", "artifact_id": "", "offset": "0"}},
		{"output-thumb", "GET", "/bot/output-thumb", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "message_id": "message", "id": "file", "kind": "output"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "message_id": "message", "id": "file", "kind": "output"}},
		{"artifact-view", "GET", "/bot/artifact-view", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "message_id": "message", "artifact_id": "artifact"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "message_id": "message", "artifact_id": "artifact"}},
		{"artifact-asset", "GET", "/bot/artifact-asset", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "message_id": "message", "artifact_id": "artifact", "output_sha256": strings.Repeat("a", 64), "asset_sha256": strings.Repeat("b", 64), "variant": "preview"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "message_id": "message", "artifact_id": "artifact", "output_sha256": strings.Repeat("a", 64), "asset_sha256": strings.Repeat("b", 64), "variant": "preview"}},
		{"attachment", "GET", "/bot/attachments/" + id, map[string]any{"machine_id": "mac-01", "bot_id": "bot", "id": id}, map[string]string{"machine_id": "mac-01"}},
		{"send-pictures", "POST", "/bot/messages", map[string]any{"fence": fence, "text": "", "quote_message_id": "", "images": []any{"data:image/png;base64,cG5n"}}, nil},
		{"projects", "GET", "/v1/project-assistant-targets", map[string]any{"machine_id": "mac-01", "cursor": "page", "page_size": 100}, map[string]string{"machine_id": "mac-01", "cursor": "page", "page_size": "100"}},
		{"list", "GET", "", map[string]any{"machine_id": "mac-01", "query": "search", "cursor": "page", "page_size": 2}, map[string]string{"machine_id": "mac-01", "query": "search", "cursor": "page", "page_size": "2"}},
		{"get", "GET", "/bot", key, map[string]string{"machine_id": "mac-01"}},
		{"handoff-card", "GET", "/bot/handoff-card", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat"}},
		{"handoff-card-write", "POST", "/bot/handoff-card", map[string]any{"fence": fence, "action": "edit", "ref": map[string]any{"id": "card", "revision": 1}, "text": "Reviewed summary"}, nil},
		{"memory-view", "GET", "/bot/memory-view", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "source_epoch": "", "layer": "", "entry_id": "", "revision": ""}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "source_epoch": "", "layer": "", "entry_id": "", "revision": ""}},
		{"configuration-profile", "GET", "/bot/configuration", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "agent": "codex", "model": "", "login_profile": ""}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "agent": "codex", "model": "", "login_profile": ""}},
		{"react", "POST", "/bot/react", map[string]any{"fence": fence, "message_id": "message", "emoji": "👍", "present": true, "expected_revision": 0}, nil},
		{"network-settings", "GET", "/bot/network-settings", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat"}},
		{"network-settings-save", "POST", "/bot/network-settings", map[string]any{"fence": fence, "expected_version": 1, "expected_revision": 0, "patch": map[string]any{"offered_to_network": map[string]any{"enabled": false}}}, nil},
		{"extensions", "GET", "/bot/extensions", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat"}},
		{"login-profiles", "GET", "/bot/login-profiles", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "agent": "codex"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "agent": "codex"}},
		{"login-secret", "POST", "/bot/login-secret", map[string]any{"fence": fence, "expected_version": 1, "profile_id": "synthetic-profile", "revision": 1, "agent": "codex", "action": "submit-key", "name": "", "target": "synthetic-target", "value": "SAFE_FIXTURE"}, nil},
		{"secret-handoff", "POST", "/bot/secret-handoff", map[string]any{"fence": fence, "offer_id": "10000000-0000-5000-8000-000000000001", "action": "submit", "value": "SAFE_BOT_SECRET_FIXTURE"}, nil},
		{"connector-credential", "POST", "/bot/connector-credential", map[string]any{"fence": fence, "expected_version": 1, "ref": map[string]any{"id": "connector:synthetic", "fingerprint": strings.Repeat("a", 64)}, "action": "prepare", "target": ""}, nil},
		{"connector-secret", "POST", "/bot/connector-secret", map[string]any{"fence": fence, "expected_version": 1, "ref": map[string]any{"id": "connector:synthetic", "fingerprint": strings.Repeat("a", 64)}, "action": "submit", "target": "synthetic-target", "value": "SAFE_CONNECTOR_FIXTURE"}, nil},
		{"login-profile", "POST", "/bot/login-profile", map[string]any{"fence": fence, "expected_version": 1, "profile_id": "", "revision": 0, "agent": "codex", "action": "create", "name": "Synthetic account"}, nil},
		{"configuration", "GET", "/bot/configuration", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "agent": "codex", "model": ""}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "agent": "codex", "model": ""}},
		{"export", "GET", "/bot/export", key, map[string]string{"machine_id": "mac-01"}},
		{"send-receipt", "GET", "/bot/send-receipt", map[string]any{"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "idempotency_key": "c6000001-0000-4000-8000-000000000001"}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "idempotency_key": "c6000001-0000-4000-8000-000000000001"}},
		{"history", "GET", "/bot/messages", map[string]any{"key": key, "conversation_id": "chat", "before_seq": 3, "page_size": 2}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "before_seq": "3", "page_size": "2"}},
		{"view", "GET", "/bot/view", map[string]any{"key": key, "conversation_id": "chat", "mode": "snapshot", "source_epoch": "", "cursor": "", "after_seq": 0, "page_size": 100}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "mode": "snapshot", "source_epoch": "", "cursor": "", "after_seq": "0", "page_size": "100"}},
		{"view-follow", "GET", "/bot/view-follow", map[string]any{"key": key, "conversation_id": "chat", "source_epoch": "epoch", "after_seq": 3, "page_size": 2}, map[string]string{"machine_id": "mac-01", "conversation_id": "chat", "mode": "events", "source_epoch": "epoch", "cursor": "", "after_seq": "3", "page_size": "2", "team_cards": "true", "defer_trace_count": "true"}},
		{"events", "GET", "/bot/events", map[string]any{"key": key, "after_seq": 3, "page_size": 2}, map[string]string{"machine_id": "mac-01", "after_seq": "3", "page_size": "2"}},
		{"create", "POST", "", map[string]any{"settings": map[string]any{"target": map[string]any{"machine_id": "mac-01", "project_id": "project"}, "name": "Name", "appearance": appearance, "agent": "codex", "permission_policy": "ask", "instructions": "", "role_snapshot_ref": ""}}, nil},
		{"edit", "PATCH", "/bot", map[string]any{"settings": map[string]any{"expected_version": 1, "name": "Name", "appearance": appearance, "instructions": ""}}, nil},
		{"send", "POST", "/bot/messages", map[string]any{"fence": fence, "text": "hello", "quote_message_id": ""}, nil},
		{"stop", "POST", "/bot/stop", map[string]any{"fence": fence, "turn_id": "turn"}, nil},
		{"answer", "POST", "/bot/permissions/offer/answer", map[string]any{"fence": fence, "offer_id": "offer", "option_id": "option", "turn_id": "turn"}, nil},
		{"read", "POST", "/bot/read", map[string]any{"cursor": map[string]any{"key": key, "conversation_id": "chat", "reader_id": "hint", "message_seq": 2}}, nil},
		{"observed", "POST", "/bot/observed", map[string]any{"receipt_id": "receipt", "event_seq": 2}, nil},
		{"forget", "POST", "/bot/memory/forget", map[string]any{"project": project, "expected_revision": 1, "source_ids": []any{"source"}}, nil},
		{"dream-undo", "POST", "/bot/memory/dream-undo", map[string]any{"dream_id": "dream-run"}, nil},
		{"memory", "POST", "/bot/memory", map[string]any{"expected_revision": 1, "entry": map[string]any{"id": "memory", "key": key, "project": project, "text": "remember", "sources": []any{}, "revision": 1, "forgotten": false}}, nil},
		{"visibility", "POST", "/bot/visibility", map[string]any{"hidden": true}, nil},
		{"delete", "POST", "/bot/delete", map[string]any{}, nil},
		{"rules", "GET", "/bot/rules", key, map[string]string{"machine_id": "mac-01"}},
		{"send-now", "POST", "/bot/send-now", map[string]any{"fence": fence, "turn_id": "turn"}, nil},
		{"queue-edit", "POST", "/bot/queue-edit", map[string]any{"fence": fence, "turn_id": "turn", "action": "save", "edit_id": "edit", "text": "Revised message"}, nil},
		{"rule-remove", "POST", "/bot/rules/remove", map[string]any{"rule": map[string]any{"behavior": "allow", "rule": "Bash(npm test:*)"}}, nil},
	}
	out := []operationCase{}
	for _, r := range rows {
		body := map[string]any{}
		for k, v := range r.fields {
			body[k] = v
		}
		c := operationCase{word: "project-assistants." + r.word, method: r.method, path: "/v1/project-assistants" + r.suffix, query: r.query, session: MachineReplySession}
		if r.word == "projects" {
			c.path = r.suffix
		}
		if r.word == "attachment" {
			c.answers = &router{body: "picture", media: "image/png"}
		} else {
			c.answers = &router{body: `{"contract_version":"project-assistants.v1","ok":true}`}
		}
		if r.method != "GET" {
			op := map[string]string{"handoff-card-write": "edit", "network-settings-save": "network-settings", "connector-secret": "connector-credential", "login-secret": "login-profile", "routine-save": "edit", "routine-enabled": "edit", "routine-delete": "edit", "routine-test": "edit", "routine-hook": "edit", "observed": "observe", "memory": "memory_save", "dream-undo": "memory_save", "send-pictures": "send", "send-files": "send", "send-now": "send_now", "queue-edit": "queue_edit", "rule-remove": "rule_remove"}[r.word]
			if op == "" {
				op = r.word
			}
			body["command"] = map[string]any{"key": key, "operation": op, "idempotency_key": "case-" + r.word, "content_hash": strings.Repeat("a", 64)}
			local, _ := json.Marshal(body)
			c.body2 = string(local)
			c.name = "action:case-" + r.word
		} else {
			c.name = "read:case-" + r.word
		}
		body["type"] = c.word
		body["session"] = MachineReplySession
		body["request"] = "case-" + r.word
		c.body = body
		out = append(out, c)
	}
	readDiscovery := map[string]any{"type": "project-assistants.discovery", "session": MachineReplySession,
		"request": "case-discovery", "machine_id": "mac-01", "bot_id": "bot", "collection": "projects",
		"project_id": "", "round_id": "", "group": "", "type_filter": "", "offset": 0}
	judgment := map[string]any{"machine_id": "mac-01", "idempotency_key": "case-discovery-action", "action": "judge",
		"project_id": "project", "id": "finding", "topic": "", "reason": "", "decision": "accept", "dont_raise": false, "version": 1}
	judgmentBody, _ := json.Marshal(judgment)
	judgment["type"], judgment["session"], judgment["request"], judgment["bot_id"] = "project-assistants.discovery-action", MachineReplySession, "case-discovery-action", "bot"
	out = append(out,
		operationCase{word: "project-assistants.discovery", name: "read:case-discovery", method: "GET", path: "/v1/project-assistants/bot/discovery",
			session: MachineReplySession, body: readDiscovery, query: map[string]string{"machine_id": "mac-01", "collection": "projects", "project_id": "",
				"round_id": "", "group": "", "type": "", "offset": "0"}, answers: &router{body: `{"contract_version":"project-assistants.v1"}`}},
		operationCase{word: "project-assistants.discovery-action", name: "action:case-discovery-action", method: "POST", path: "/v1/project-assistants/bot/discovery",
			session: MachineReplySession, body: judgment, body2: string(judgmentBody), answers: &router{body: `{"contract_version":"project-assistants.v1"}`}},
	)
	return append(append(append(out, projectAssistantGroupOperationCases()...), projectAssistantServerOperationCases()...), projectAssistantCommandOperationCases()...)
}

func (f projectAssistantRouter) Do(ctx context.Context, req LocalRequest) (LocalResponse, error) {
	return f(ctx, req)
}

func projectAssistantRows(t *testing.T) []cloudvocab.Operation {
	t.Helper()
	rows, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	var out []cloudvocab.Operation
	for _, row := range rows {
		if strings.HasPrefix(row.Op, "project-assistants.") {
			out = append(out, row)
		}
	}
	if len(out) != 102 {
		t.Fatalf("Bot vocabulary has %d words", len(out))
	}
	return out
}

func projectAssistantExample(t *testing.T, row cloudvocab.Operation) body {
	t.Helper()
	raw, _ := json.Marshal(row.Example)
	b, err := decodeBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	b["type"] = row.Op
	return b
}

// The original16 API58 methods retain their complete captured request contracts.
// New View Go transport checks remain mandatory; actual17th TS method/response
// joint acceptance belongs to the integrating root after both modules commit.
// No browser, daemon, pairing, provider or network is used by this legacy test.
const projectAssistantLegacy16Capture = `
import {readFileSync} from 'node:fs';
import {pathToFileURL} from 'node:url';
const root=process.argv[1];
const legacyWords=new Set(JSON.parse(process.argv[2]));
const {ProjectAssistantSourceClient,capturedAssistantRelayFetch}=await import(pathToFileURL(root+'/web/console/src/cloud/project-assistants.ts'));
const {CARRIED}=await import(pathToFileURL(root+'/web/console/src/cloud/carry-generated.ts'));
const rows=JSON.parse(readFileSync(root+'/internal/domain/cloudvocab/vocabulary.json','utf8')).operations.filter(x=>legacyWords.has(x.op));
if(legacyWords.size!==16||rows.length!==16||legacyWords.has('project-assistants.view'))throw new Error('Legacy16 must contain exactly the original API58 words');
const machine='source-one', fixtures=[], status={contract_version:'project-assistants.v1',sources:[{machine_id:machine,state:'online',access:'interactive',fresh:true,readable:true,writable:true,observed_at:'',capabilities:[]}]};
let http, sequence=0;
const connection={machineDescriptor:()=>({machine:{commands:Object.keys(CARRIED)}}),
 _machineRequest:async(machine,word,fields,kind)=>receive(word==='project-assistants.projects'?'<'.repeat(128):'captured-read-'+(++sequence),machine,word,fields,kind),
 _machineRequestAs:async(ref,machine,word,fields,kind)=>receive(ref,machine,word,fields,kind)};
function receive(ref,machine,word,fields,kind){
  fixtures.push({...http,machine,word,ref,kind,plaintext:{type:word,session:'__clawdline_machine__',request:ref,...fields}});
  const contract_version=status.contract_version;
  if(word==='project-assistants.status')return status;
  if(word==='project-assistants.list')return {contract_version,items:[],sources:status.sources,next_cursor:''};
  if(word==='project-assistants.projects')return {
    contract_version,source:status.sources[0],agents:['claude','codex'],revision:'catalog-1',
    items:[{target:{machine_id:machine,project_id:'project'},label:'Project'}],next_cursor:'next',has_more:true,
  };
  return {contract_version,echo:word};
}
const relay=capturedAssistantRelayFetch(machine,()=>connection,Object.keys(CARRIED));
const grant={accountKey:'fixture-account',readerID:'trusted-reader',machineID:machine,authorizationRevision:'revision',apiLevel:60,paired:true,online:true,writable:true};
const source=new ProjectAssistantSourceClient(grant,async(input,init)=>{http={input,method:init.method,body:init.body??null,idempotency:new Headers(init.headers).get('Idempotency-Key')};return relay(input,init)},()=>grant);
const signal=new AbortController().signal;
await source.status(signal);
for(const row of rows){const word=row.op.split('.').at(-1);if(word==='status')continue;const fields=Object.fromEntries(row.shapes[0].body.filter(key=>key!=='request'&&key!=='session').map(key=>[key,row.example[key]]));if(word==='projects')fields.machine_id=machine;const method={read:'markRead',observed:'observe',memory:'saveMemory'}[word]??word;await source[method](fields,signal);}
process.stdout.write(JSON.stringify(fixtures));
`

func TestProjectAssistantCapturedLegacy16SourceRoundTrip(t *testing.T) {
	legacy := map[string]bool{}
	for _, word := range []string{"status", "projects", "list", "get", "history", "events", "export", "create", "edit", "send", "stop", "answer", "read", "observed", "forget", "memory"} {
		legacy["project-assistants."+word] = true
	}
	words := make([]string, 0, len(legacy))
	for word := range legacy {
		words = append(words, word)
	}
	encodedWords, err := json.Marshal(words)
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is needed for the real captured SourceClient fixture")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--input-type=module", "-e", projectAssistantLegacy16Capture, root, string(encodedWords))
	raw, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("capture: %v %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	var fixtures []struct {
		Input       string          `json:"input"`
		Method      string          `json:"method"`
		Body        *string         `json:"body"`
		Idempotency *string         `json:"idempotency"`
		Machine     string          `json:"machine"`
		Word        string          `json:"word"`
		Ref         string          `json:"ref"`
		Kind        string          `json:"kind"`
		Plaintext   json.RawMessage `json:"plaintext"`
	}
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 16 {
		t.Fatalf("captured %d methods, want the original16 API58 methods", len(fixtures))
	}
	seen := map[string]bool{}
	for _, fixture := range fixtures {
		t.Run(fixture.Word, func(t *testing.T) {
			if !legacy[fixture.Word] {
				t.Fatalf("non-legacy method captured as API58 compatibility: %s", fixture.Word)
			}
			if seen[fixture.Word] {
				t.Fatalf("duplicate %s", fixture.Word)
			}
			seen[fixture.Word] = true
			u, err := url.Parse(fixture.Input)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			bridge := Bridge{MachineID: fixture.Machine, AllowCommands: func() bool { return true }, Router: projectAssistantRouter(func(_ context.Context, request LocalRequest) (LocalResponse, error) {
				calls++
				actor := actorDevice
				if request.Method != fixture.Method || request.Path != u.EscapedPath() || request.Viewer != "authenticated-device" || request.Header[actorHeader] != actor {
					t.Errorf("HTTP identity/method/path: %+v", request)
				}
				query := map[string]string{}
				for key, value := range u.Query() {
					query[key] = value[0]
				}
				if !reflect.DeepEqual(query, request.Query) && !(len(query) == 0 && len(request.Query) == 0) {
					t.Errorf("query=%v want %v", request.Query, query)
				}
				if fixture.Body == nil {
					if request.Body != nil {
						t.Fatal("GET gained body")
					}
				} else {
					var got, want any
					json.Unmarshal(request.Body, &got)
					json.Unmarshal([]byte(*fixture.Body), &want)
					if !reflect.DeepEqual(got, want) {
						t.Errorf("body=%s want %s", request.Body, *fixture.Body)
					}
					if request.Header["Idempotency-Key"] != *fixture.Idempotency || fixture.Ref != *fixture.Idempotency {
						t.Fatal("stable command ref changed")
					}
				}
				return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1","receipt":{"id":"same-receipt"}}`)}, nil
			})}
			answer := bridge.Handle(context.Background(), Command{Channel: "ctl/" + fixture.Machine, Class: ClassCtl, Sender: "authenticated-device", Plaintext: fixture.Plaintext})
			if !answer.OK() || calls != 1 || answer.Name != fixture.Kind+":"+fixture.Ref {
				t.Fatalf("answer=%+v calls=%d", answer, calls)
			}
			body := answerOf(t, answer)["body"].(map[string]any)
			if body["receipt"].(map[string]any)["id"] != "same-receipt" {
				t.Fatal("receipt lost")
			}
		})
	}
	for word := range legacy {
		if !seen[word] {
			t.Errorf("uncaptured original API58 method %s", word)
		}
	}
}

func TestProjectAssistantReplyInputSettingCrossesCloud(t *testing.T) {
	for _, row := range projectAssistantRows(t) {
		if row.Op != "project-assistants.edit" && row.Op != "project-assistants.team-settings" {
			continue
		}
		t.Run(row.Op, func(t *testing.T) {
			fields := projectAssistantExample(t, row)
			settings := fields["settings"].(map[string]any)
			settings["reply_input"] = "steer"
			settings["base"] = map[string]any{"name": settings["name"], "appearance": settings["appearance"], "instructions": "", "reply_input": "queue"}
			calls := 0
			bridge := open(projectAssistantRouter(func(_ context.Context, req LocalRequest) (LocalResponse, error) {
				calls++
				var form struct {
					Settings struct {
						ReplyInput string `json:"reply_input"`
						Base       struct {
							ReplyInput string `json:"reply_input"`
						}
					}
				}
				if err := json.Unmarshal(req.Body, &form); err != nil || form.Settings.ReplyInput != "steer" || form.Settings.Base.ReplyInput != "queue" {
					t.Fatalf("forwarded settings: %s, %v", req.Body, err)
				}
				return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1","bot":{"reply_input":"steer"}}`)}, nil
			}))
			if answer := bridge.Handle(t.Context(), request(t, ClassCtl, fields)); !answer.OK() || calls != 1 {
				t.Fatalf("Cloud did not carry the setting: %d, calls %d", answer.Status, calls)
			}
			settings["reply_input"] = "unknown"
			if answer := bridge.Handle(t.Context(), request(t, ClassCtl, fields)); answer.OK() || calls != 1 {
				t.Fatalf("invalid setting reached the machine: %d, calls %d", answer.Status, calls)
			}
		})
	}
}

// A phone built before reply_input existed sends settings and a base without
// it. Cloud forwards them without inventing a value, so the machine reads the
// absent choice as steering; a stored Bot without a value reads back as steer.
func TestProjectAssistantReplyInputAbsentFromAnOlderPhoneStaysAbsent(t *testing.T) {
	for _, row := range projectAssistantRows(t) {
		if row.Op != "project-assistants.edit" && row.Op != "project-assistants.team-settings" {
			continue
		}
		t.Run(row.Op, func(t *testing.T) {
			fields := projectAssistantExample(t, row)
			settings := fields["settings"].(map[string]any)
			delete(settings, "reply_input")
			settings["base"] = map[string]any{"name": settings["name"], "appearance": settings["appearance"], "instructions": ""}
			calls := 0
			bridge := open(projectAssistantRouter(func(_ context.Context, req LocalRequest) (LocalResponse, error) {
				calls++
				var form struct {
					Settings map[string]json.RawMessage `json:"settings"`
				}
				if err := json.Unmarshal(req.Body, &form); err != nil {
					t.Fatal(err)
				}
				var base map[string]json.RawMessage
				_ = json.Unmarshal(form.Settings["base"], &base)
				if _, ok := form.Settings["reply_input"]; ok {
					t.Fatalf("Cloud invented a reply_input: %s", req.Body)
				}
				if _, ok := base["reply_input"]; ok {
					t.Fatalf("Cloud invented a base reply_input: %s", req.Body)
				}
				return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1","bot":{"reply_input":"steer"}}`)}, nil
			}))
			if answer := bridge.Handle(t.Context(), request(t, ClassCtl, fields)); !answer.OK() || calls != 1 {
				t.Fatalf("Cloud refused an older phone's settings: %d, calls %d", answer.Status, calls)
			}
		})
	}
}

func TestProjectAssistantMemoryViewCloudPage(t *testing.T) {
	calls := 0
	bridge := open(projectAssistantRouter(func(_ context.Context, req LocalRequest) (LocalResponse, error) {
		calls++
		if req.Method != "GET" || req.Path != "/v1/project-assistants/bot/memory-view" ||
			req.Query["page"] != "2" || req.Query["page_size"] != "25" ||
			req.Query["source_epoch"] != "epoch" || req.Query["layer"] != "project" {
			t.Fatalf("wrong forwarded page: %+v", req)
		}
		return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1"}`)}, nil
	}))
	fields := body{"type": "project-assistants.memory-view", "session": MachineReplySession, "request": "memory-page",
		"machine_id": "mac-01", "bot_id": "bot", "conversation_id": "chat", "source_epoch": "epoch", "layer": "project",
		"entry_id": "", "revision": "", "page": 2, "page_size": 25}
	answer := bridge.Handle(t.Context(), request(t, ClassCtl, fields))
	if !answer.OK() || calls != 1 {
		t.Fatal("bounded page was not carried", answer.Status, calls)
	}
}

func TestProjectAssistantInvalidEnvelopeNeverReachesLocal(t *testing.T) {
	for _, row := range projectAssistantRows(t) {
		t.Run(row.Op, func(t *testing.T) {
			base := projectAssistantExample(t, row)
			var mutations []body
			for key := range base {
				if key == "type" || key == "session" || key == "request" {
					continue
				}
				missing := cloneBody(base)
				delete(missing, key)
				// Optional picture/reply targets may be absent; null still is not.
				// A room line keeps either its text or its pictures: the example
				// carries both, so either one alone is a declared shape.
				optional := row.Op == "project-assistants.send-files" && key == "images" || row.Op == "project-assistants.group-send" && (key == "reply_to_author" || key == "quote" || key == "images" || key == "text") || row.Op == "project-assistants.login-profile" && key == "kind" || row.Op == "project-assistants.login-secret" && key == "kind"
				if key == "handoff" || row.Op == "project-assistants.handoff-card-write" && key == "ref" || row.Op == "project-assistants.projects" && (key == "include_gemini" || key == "include_known") || row.Op == "project-assistants.answer" && key == "text" {
					optional = true
				}
				if !optional {
					mutations = append(mutations, missing)
				}
				null := cloneBody(base)
				null[key] = nil
				mutations = append(mutations, null)
			}
			extra := cloneBody(base)
			extra["principal"] = "forged"
			mutations = append(mutations, extra)
			if row.Kind == cloudvocab.Command && base["command"] != nil {
				for _, path := range []string{"command.key.bot_id", "command.operation", "command.idempotency_key", "command.key.machine_id"} {
					changed := cloneBody(base)
					setProjectAssistantField(changed, path, "wrong")
					mutations = append(mutations, changed)
				}
				// A different valid Bot ID is not inherently malformed. Replace that
				// probe with a path escape, and test actual cross-field conflicts.
				setProjectAssistantField(mutations[len(mutations)-4], "command.key.bot_id", "../other")
				mutations = mutations[:len(mutations)-1] // machine mismatch is checked by the host's trusted source
				for _, path := range []string{"fence.key.bot_id", "cursor.key.bot_id", "entry.key.bot_id", "settings.target.machine_id", "project.machine_id", "entry.project.machine_id"} {
					if _, present := base.genLookup(path); present {
						changed := cloneBody(base)
						setProjectAssistantField(changed, path, "foreign")
						mutations = append(mutations, changed)
					}
				}
				changed := cloneBody(base)
				changed["command"].(map[string]any)["credential"] = "forged"
				mutations = append(mutations, changed)
			}
			if strings.HasPrefix(row.Op, "project-assistants.dev-server") {
				changed := cloneBody(base)
				setProjectAssistantField(changed, "key.bot_id", "../other")
				mutations = append(mutations, changed)
				changed = cloneBody(base)
				changed["key"].(map[string]any)["credential"] = "forged"
				mutations = append(mutations, changed)
				if row.Kind == cloudvocab.Command {
					changed = cloneBody(base)
					changed["idempotency_key"] = "wrong"
					mutations = append(mutations, changed)
				}
			}
			for _, path := range []string{"page", "page_size", "before_seq", "after_seq", "event_seq", "expected_revision", "revision", "fence.generation", "settings.expected_version", "cursor.message_seq", "quote.seq", "message_seq", "group_version", "handoff.revision", "ref.revision"} {
				if path == "revision" && !strings.HasPrefix(row.Op, "project-assistants.dev-server-") {
					continue // Memory-view revision is an opaque string, not this CAS integer.
				}
				if _, present := base.genLookup(path); !present {
					continue
				}
				for _, value := range []any{json.Number("1.1"), json.Number("1e0"), json.Number("-1"), json.Number("9007199254740992"), "1", nil} {
					changed := cloneBody(base)
					setProjectAssistantField(changed, path, value)
					mutations = append(mutations, changed)
				}
			}
			if row.Op == "project-assistants.group-send" {
				for _, quote := range []any{map[string]any{"seq": 0}, map[string]any{"seq": 1, "text": "forged"}, map[string]any{"seq": 1, "author": map[string]any{"machine_id": "mac-01", "bot_id": "other"}}} {
					changed := cloneBody(base)
					changed["quote"] = quote
					mutations = append(mutations, changed)
				}
			}
			for i, changed := range mutations {
				calls := 0
				bridge := open(projectAssistantRouter(func(context.Context, LocalRequest) (LocalResponse, error) {
					calls++
					return LocalResponse{Status: 200, Body: []byte(`{}`)}, nil
				}))
				answer := bridge.Handle(context.Background(), request(t, ClassCtl, changed))
				if answer.OK() || calls != 0 {
					t.Errorf("mutation %d accepted or routed (%d): %s", i, calls, describeBody(changed))
				}
			}
		})
	}
}

func setProjectAssistantField(b body, path string, value any) {
	parts := strings.Split(path, ".")
	object := map[string]any(b)
	for _, part := range parts[:len(parts)-1] {
		object = object[part].(map[string]any)
	}
	object[parts[len(parts)-1]] = value
}

func TestProjectAssistantBotIDsAndNestedLookup(t *testing.T) {
	for _, id := range []string{"status", "roster-events", ".", "..", "a/b", `a\b`, "a\x00b", "a\u0085b", ""} {
		if projectAssistantBotID(id) {
			t.Errorf("accepted id %q", id)
		}
	}
	if !projectAssistantBotID("機器人 🌱") {
		t.Fatal("Unicode segment refused")
	}
	b := body{"command": map[string]any{"key": map[string]any{"bot_id": "nested"}}, "command.key.bot_id": "literal", "array": []any{map[string]any{"bot_id": "wrong"}}, "string": "text"}
	if b.genAt("command.key.bot_id") != "nested" {
		t.Fatal("read dotted literal key")
	}
	for _, path := range []string{"command.missing.bot_id", "command.key.bot_id.secret", "array.bot_id", "string.bot_id", "foreign.bot_id"} {
		if _, ok := b.genLookup(path); ok {
			t.Errorf("looked up %s", path)
		}
	}
	if b.genAt("string") != "text" {
		t.Fatal("ordinary field changed")
	}
}

func TestProjectAssistantReadLevelAndLiveAuthority(t *testing.T) {
	for _, row := range projectAssistantRows(t) {
		t.Run(row.Op, func(t *testing.T) {
			calls := 0
			requires := []bool{}
			bridge := open(projectAssistantRouter(func(_ context.Context, _ LocalRequest) (LocalResponse, error) {
				calls++
				if row.Op == "project-assistants.attachment" {
					return LocalResponse{Status: 200, Body: []byte("picture"), ContentType: "image/png"}, nil
				}
				return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1"}`)}, nil
			}))
			bridge.AllowCommands = func() bool { return false }
			bridge.Authority = func(_ context.Context, sender string, key ed25519.PublicKey, write bool) Authority {
				if sender != "viewer-device-01" || string(key) != "verified-key" {
					t.Fatal("trusted sender context changed")
				}
				requires = append(requires, write)
				return Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true, WriteGateAllows: !write}
			}
			cmd := request(t, ClassCtl, projectAssistantExample(t, row))
			cmd.VerifiedKey = []byte("verified-key")
			answer := bridge.Handle(context.Background(), cmd)
			if row.WriteGate {
				if answer.OK() || calls != 0 {
					t.Fatal("content write passed disabled gate")
				}
			} else {
				if !answer.OK() || calls != 1 {
					t.Fatalf("read/metadata denied: %+v", answer)
				}
			}
			if row.Kind == cloudvocab.Command && !row.WriteGate && !reflect.DeepEqual(requires, []bool{false}) {
				t.Fatalf("metadata asked for content permission: %v", requires)
			}
			if row.Kind == cloudvocab.Command {
				bridge.AllowCommands = func() bool { return true }
				calls = 0
				bridge.Authority = func(context.Context, string, ed25519.PublicKey, bool) Authority {
					return Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: false, WriteGateAllows: true}
				}
				answer = bridge.Handle(context.Background(), cmd)
				if answer.OK() || calls != 0 {
					t.Fatal("revoked sender reached Local")
				}
			}
		})
	}
}

func TestProjectAssistantFailureAndCapacity(t *testing.T) {
	rows := projectAssistantRows(t)
	var row cloudvocab.Operation
	for _, r := range rows {
		if r.Op == "project-assistants.export" {
			row = r
		}
	}
	base := projectAssistantExample(t, row)
	for _, code := range []pa.ErrorCode{pa.StaleGeneration, pa.CapacityFull, pa.OutcomeUnknown} {
		body := projectAssistantReplyFailure(code, "fence")
		var value map[string]any
		json.Unmarshal(body, &value)
		value["error"].(map[string]any)["retry_after_seconds"] = 7
		body, _ = json.Marshal(value)
		answer := open(&router{status: 429, body: string(body)}).Handle(context.Background(), request(t, ClassCtl, base))
		if answer.Status != 429 || answer.Code != string(code) || !projectAssistantSame(answerOf(t, answer)["body"], value) {
			t.Fatalf("source refusal lost: %+v", answer)
		}
	}
	name := "read:" + row.Example["request"].(string)
	empty := []byte(`{"contract_version":"project-assistants.v1","secret":""}`)
	overhead := len(payload(name, 200, empty, nil))
	for _, delta := range []int{0, 1} {
		secret := "合成容量測試資料"
		repeated := secret + strings.Repeat("x", ReadPlaintextBytesLimit-overhead-len(secret)+delta)
		body, _ := json.Marshal(map[string]string{"contract_version": pa.ContractVersion, "secret": repeated})
		answer := open(&router{body: string(body)}).Handle(context.Background(), request(t, ClassCtl, base))
		if delta == 0 {
			if !answer.OK() || len(answer.Payload) != ReadPlaintextBytesLimit {
				t.Fatalf("at-boundary bytes=%d status=%d", len(answer.Payload), answer.Status)
			}
			continue
		}
		if answer.Status != 429 || answer.Code != "pa_capacity_full" || strings.Contains(string(answer.Payload), secret) {
			t.Fatalf("oversize content/status: status=%d code=%s bytes=%d", answer.Status, answer.Code, len(answer.Payload))
		}
		failure := answerOf(t, answer)["body"].(map[string]any)
		if failure["contract_version"] != pa.ContractVersion || failure["error"].(map[string]any)["field"] != "cloud_reply_bytes" {
			t.Fatal("typed capacity failure missing")
		}
		t.Logf("source bytes=%d complete payload bytes=%d plaintext limit=%d failure payload bytes=%d", len(body), len(payload(name, 200, body, nil)), ReadPlaintextBytesLimit, len(answer.Payload))
	}
	for _, bad := range []string{`{"contract_version":"other","error":{"code":"pa_capacity_full","field":"x","retry_after_seconds":0}}`, `{"contract_version":"project-assistants.v1","error":{"code":"not-a-pa-code","field":"x","retry_after_seconds":0}}`, `{"contract_version":"project-assistants.v1","error":{"code":"pa_capacity_full","field":"x","retry_after_seconds":0,"credential":"secret"}}`} {
		if _, ok := projectAssistantFailure(LocalResponse{Status: 429, Body: []byte(bad)}); ok {
			t.Fatal("untyped envelope crossed partial hook")
		}
	}
}

func TestProjectAssistantHistoryAndExportByteBounds(t *testing.T) {
	var historyRow, exportRow cloudvocab.Operation
	for _, row := range projectAssistantRows(t) {
		if row.Op == "project-assistants.history" {
			historyRow = row
		}
		if row.Op == "project-assistants.export" {
			exportRow = row
		}
	}
	for _, char := range []string{"x", "<"} {
		messages := make([]contract.ProjectAssistantMessage, pa.MaxPageRows)
		for i := range messages {
			messages[i] = contract.ProjectAssistantMessage{ID: "message", Seq: int64(i + 1), Text: strings.Repeat(char, pa.MaxMessageBytes), Kind: contract.ProjectAssistantMessageKindAssistant}
		}
		history := contract.ProjectAssistantHistoryResponse{ContractVersion: pa.ContractVersion, Items: messages, HasMore: true, NextBeforeSeq: 1}
		export := contract.ProjectAssistantExport{ContractVersion: pa.ContractVersion, SchemaVersion: pa.SchemaVersion, Messages: messages}
		for _, fixture := range []struct {
			row   cloudvocab.Operation
			value any
		}{{historyRow, history}, {exportRow, export}} {
			raw, err := json.Marshal(fixture.value)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			bridge := open(projectAssistantRouter(func(context.Context, LocalRequest) (LocalResponse, error) {
				calls++
				return LocalResponse{Status: 200, Body: raw}, nil
			}))
			answer := bridge.Handle(context.Background(), request(t, ClassCtl, projectAssistantExample(t, fixture.row)))
			fullBytes := len(payload("read:"+fixture.row.Example["request"].(string), 200, raw, nil))
			if calls != 1 {
				t.Fatal("read retried")
			}
			if char == "x" {
				if !answer.OK() || len(answer.Payload) != fullBytes || !projectAssistantSame(answerOf(t, answer)["body"], fixture.value) {
					t.Fatal("bounded response changed")
				}
			} else {
				if answer.Status != 429 || answer.Code != "pa_capacity_full" || len(answer.Payload) > ReadPlaintextBytesLimit || strings.Contains(string(answer.Payload), "next_before_seq") || strings.Contains(string(answer.Payload), "message") {
					t.Fatal("oversized content/cursor escaped")
				}
			}
			t.Logf("%s char=%q rows=%d text bytes/row=%d source JSON bytes=%d full payload bytes=%d limit=%d answer status=%d answer bytes=%d", fixture.row.Op, char, len(messages), pa.MaxMessageBytes, len(raw), fullBytes, ReadPlaintextBytesLimit, answer.Status, len(answer.Payload))
		}
	}
	// Invalid/missing contracts are unknown outcomes, never a successful empty page.
	for _, raw := range []string{`{}`, `null`, `[]`, `{"contract_version":"other"}`} {
		answer := open(&router{body: raw}).Handle(context.Background(), request(t, ClassCtl, projectAssistantExample(t, exportRow)))
		if answer.Status != 502 || answer.Code != "pa_outcome_unknown" {
			t.Fatalf("unknown source became success: %+v", answer)
		}
	}
}

func TestProjectAssistantMachineReplyIsolation(t *testing.T) {
	var row cloudvocab.Operation
	for _, r := range projectAssistantRows(t) {
		if r.Op == "project-assistants.get" {
			row = r
		}
	}
	for _, machine := range []string{"source-one", "source-two"} {
		calls := 0
		bridge := Bridge{MachineID: machine, Router: projectAssistantRouter(func(_ context.Context, req LocalRequest) (LocalResponse, error) {
			calls++
			if req.Query["machine_id"] != machine {
				t.Fatal("source machine substituted")
			}
			return LocalResponse{Status: 200, Body: []byte(`{"contract_version":"project-assistants.v1"}`)}, nil
		})}
		b := projectAssistantExample(t, row)
		b["machine_id"] = machine
		cmd := request(t, ClassCtl, b)
		cmd.Channel = "ctl/" + machine
		if answer := bridge.Handle(context.Background(), cmd); !answer.OK() || calls != 1 {
			t.Fatalf("own source denied: %+v", answer)
		}
		cmd.Channel = "ctl/foreign"
		calls = 0
		if answer := bridge.Handle(context.Background(), cmd); answer.Code != "wrong_machine" || calls != 0 {
			t.Fatal("foreign machine route reached Local")
		}
	}
}

// A legal worst-case correlation name expands under Go's JSON HTML escaping.
// Exercise the real Bridge rather than measuring a literal operation name.
func TestProjectAssistantProjectsEscapedCorrelationCapacity(t *testing.T) {
	var row cloudvocab.Operation
	for _, candidate := range projectAssistantRows(t) {
		if candidate.Op == "project-assistants.projects" {
			row = candidate
		}
	}
	base := projectAssistantExample(t, row)
	base["request"] = strings.Repeat("<", 128)
	name := "read:" + base["request"].(string)
	empty := []byte(`{"contract_version":"project-assistants.v1","label":""}`)
	overhead := len(payload(name, 200, empty, nil))
	for _, delta := range []int{0, 1} {
		raw, _ := json.Marshal(map[string]string{"contract_version": pa.ContractVersion, "label": strings.Repeat("x", ReadPlaintextBytesLimit-overhead+delta)})
		bridge := open(&router{body: string(raw)})
		answer := bridge.Handle(context.Background(), request(t, ClassCtl, base))
		if delta == 0 {
			if !answer.OK() || answer.Name != name || len(answer.Payload) != ReadPlaintextBytesLimit {
				t.Fatalf("legal full correlation boundary: status=%d bytes=%d name=%q", answer.Status, len(answer.Payload), answer.Name)
			}
		} else if answer.Status != 429 || answer.Code != "pa_capacity_full" || len(answer.Payload) > ReadPlaintextBytesLimit {
			t.Fatalf("overflow: status=%d code=%s bytes=%d", answer.Status, answer.Code, len(answer.Payload))
		}
		t.Logf("delta=%d correlation bytes=%d source bytes=%d full candidate bytes=%d answer bytes=%d status=%d", delta, len(base["request"].(string)), len(raw), len(payload(name, 200, raw, nil)), len(answer.Payload), answer.Status)
	}
	for _, code := range []pa.ErrorCode{pa.CursorExpired, pa.CapacityFull, pa.ContextStale, pa.Revoked, pa.Expired} {
		raw := projectAssistantReplyFailure(code, "project_catalog")
		answer := open(&router{status: 409, body: string(raw)}).Handle(context.Background(), request(t, ClassCtl, base))
		if answer.Status != 409 || answer.Code != string(code) || !projectAssistantSame(answerOf(t, answer)["body"], json.RawMessage(raw)) {
			t.Fatalf("catalog refusal lost: %+v", answer)
		}
	}
}

func TestProjectAssistantAttachmentReplyIntegrityAndCapacity(t *testing.T) {
	for _, media := range []string{"image/png", "image/jpeg", "image/gif", "image/webp"} {
		data := []byte("picture")
		digest := sha256.Sum256(data)
		p := plan{id: hex.EncodeToString(digest[:]), name: "read:" + strings.Repeat("<", 128)}
		raw, refusal := projectAssistantAttachmentReply(p, LocalResponse{Status: 200, ContentType: media, Body: data})
		if refusal.Code != "" || !strings.Contains(string(raw), `"data":"cGljdHVyZQ=="`) {
			t.Fatalf("%s: %s %+v", media, raw, refusal)
		}
		for _, changed := range []LocalResponse{{Status: 200, ContentType: "image/svg+xml", Body: data}, {Status: 200, ContentType: media, Body: []byte("changed")}} {
			raw, _ = projectAssistantAttachmentReply(p, changed)
			if !strings.Contains(string(raw), `"code":"pa_invalid"`) {
				t.Fatal("invalid bytes or media passed", string(raw))
			}
		}
	}
	// At the exact complete-envelope limit, base64 plus the escaped correlation
	// name fits; the next source byte must become a typed capacity refusal.
	name := "read:" + strings.Repeat("<", 128)
	empty, _ := json.Marshal(map[string]any{"contract_version": pa.ContractVersion, "id": strings.Repeat("a", 64), "media_type": "image/png", "byte_count": 1, "data": ""})
	// Find the largest fitting source byte count using the production serializer.
	lo, hi := 0, ReadPlaintextBytesLimit
	for lo < hi {
		n := (lo + hi + 1) / 2
		raw := strings.Replace(string(empty), `"byte_count":1`, fmt.Sprintf(`"byte_count":%d`, n), 1)
		size := len(payload(name, 200, []byte(raw), nil)) + 4*((n+2)/3)
		if size <= ReadPlaintextBytesLimit {
			lo = n
		} else {
			hi = n - 1
		}
	}
	for _, n := range []int{lo, lo + 1} {
		data := []byte(strings.Repeat("x", n))
		sum := sha256.Sum256(data)
		raw, _ := projectAssistantAttachmentReply(plan{id: hex.EncodeToString(sum[:]), name: name}, LocalResponse{Status: 200, ContentType: "image/png", Body: data})
		if n == lo {
			if strings.Contains(string(raw), `"error"`) {
				t.Fatal("fitting reply refused", string(raw))
			}
		} else if !strings.Contains(string(raw), `"code":"pa_capacity_full"`) {
			t.Fatal("oversized base64 reply published")
		}
	}
}

// The server API uses source-owned handles and a top-level idempotency key,
// rather than an Agent command that can supply a new executable.
func projectAssistantServerOperationCases() []operationCase {
	key := map[string]any{"machine_id": "mac-01", "bot_id": "bot"}
	rows := []operationCase{}
	for _, action := range []string{"list", "logs", "start", "restart", "stop", "remove"} {
		word, method, path := "dev-server-"+action, "POST", "/v1/project-assistants/bot/dev-servers/server/"+action
		fields := map[string]any{"key": key, "id": "server"}
		query := map[string]string(nil)
		if action == "list" || action == "logs" {
			method = "GET"
			query = map[string]string{"machine_id": "mac-01"}
			if action == "list" {
				word = "dev-servers"
				path = "/v1/project-assistants/bot/dev-servers"
				delete(fields, "id")
			}
		} else {
			fields["fingerprint"] = strings.Repeat("f", 64)
			fields["attempt"] = "attempt"
			fields["revision"] = 2
			fields["idempotency_key"] = "case-" + word
		}
		c := operationCase{word: "project-assistants." + word, method: method, path: path, query: query, session: MachineReplySession, answers: &router{body: `{"contract_version":"project-assistants.v1","servers":[]}`}}
		if method == "GET" {
			c.name = "read:case-" + word
		} else {
			c.name = "action:case-" + word
			raw, _ := json.Marshal(fields)
			c.body2 = string(raw)
		}
		fields["type"] = c.word
		fields["session"] = MachineReplySession
		fields["request"] = "case-" + word
		c.body = fields
		rows = append(rows, c)
	}
	floors := `{"contract_version":"project-assistants.v1","machine_id":"mac-01","version":1,"floors":[{"project_id":"project","floor":2}]}`
	rows = append(rows, operationCase{word: "project-assistants.tower-floors", method: "GET", path: "/v1/project-assistant-floors",
		query: map[string]string{"machine_id": "mac-01"}, session: MachineReplySession, name: "read:case-tower-floors", answers: &router{body: floors},
		body: map[string]any{"type": "project-assistants.tower-floors", "session": MachineReplySession, "request": "case-tower-floors", "machine_id": "mac-01"}})
	found := `{"contract_version":"project-assistants.v1","machine_id":"mac-01","terms":["deploy"],"bots":[],"truncated":false}`
	rows = append(rows, operationCase{word: "project-assistants.message-search", method: "GET", path: "/v1/project-assistant-message-search",
		query: map[string]string{"machine_id": "mac-01", "query": "deploy", "bot_id": "bot-1"}, session: MachineReplySession, name: "read:case-message-search", answers: &router{body: found},
		body: map[string]any{"type": "project-assistants.message-search", "session": MachineReplySession, "request": "case-message-search", "machine_id": "mac-01", "query": "deploy", "bot_id": "bot-1"}})
	save := map[string]any{"machine_id": "mac-01", "idempotency_key": "case-tower-floor-save", "expected_version": 0, "project_id": "project", "floor": 2}
	raw, _ := json.Marshal(save)
	save["type"], save["session"], save["request"] = "project-assistants.tower-floor-save", MachineReplySession, "case-tower-floor-save"
	rows = append(rows, operationCase{word: "project-assistants.tower-floor-save", method: "POST", path: "/v1/project-assistant-floors",
		session: MachineReplySession, name: "action:case-tower-floor-save", answers: &router{body: floors}, body2: string(raw), body: save})
	shared := `{"contract_version":"project-assistants.v1","machine_id":"mac-01","settings":{"version":1,"rules":[],"memory":[]},"agents":[],"limits":{}}`
	rows = append(rows, operationCase{word: "project-assistants.shared-settings", method: "GET", path: "/v1/project-assistant-shared-settings",
		query: map[string]string{"machine_id": "mac-01"}, session: MachineReplySession, name: "read:case-shared-settings", answers: &router{body: shared},
		body: map[string]any{"type": "project-assistants.shared-settings", "session": MachineReplySession, "request": "case-shared-settings", "machine_id": "mac-01"}})
	put := map[string]any{"machine_id": "mac-01", "idempotency_key": "case-shared-settings-save", "expected_version": 0,
		"settings": map[string]any{"version": 0, "rules": []any{}, "memory": []any{map[string]any{"id": "m", "text": "Answer first", "scope": map[string]any{"all": true}}}}}
	raw, _ = json.Marshal(put)
	put["type"], put["session"], put["request"] = "project-assistants.shared-settings-save", MachineReplySession, "case-shared-settings-save"
	rows = append(rows, operationCase{word: "project-assistants.shared-settings-save", method: "PUT", path: "/v1/project-assistant-shared-settings",
		session: MachineReplySession, name: "action:case-shared-settings-save", answers: &router{body: shared}, body2: string(raw), body: put})
	return append(rows, charterOperationCases()...)
}

// charterOperationCases cross each team charter word once, as the local
// route the source serves it.
func charterOperationCases() []operationCase {
	const path = "/v1/project-assistant-charters"
	charter := `{"contract_version":"project-assistants.v1","machine_id":"mac-01","project_id":"project","version":1,"text":"Lead plans.","history":[],"pending_proposals":0,"limits":{}}`
	var rows []operationCase
	read := func(word, sub string, query map[string]string) {
		body := map[string]any{"type": "project-assistants." + word, "session": MachineReplySession, "request": "case-" + word}
		for k, v := range query {
			body[k] = v
			if k == "version" {
				body[k] = 0
			}
		}
		rows = append(rows, operationCase{word: "project-assistants." + word, method: "GET", path: path + sub, query: query, session: MachineReplySession,
			name: "read:case-" + word, answers: &router{body: charter}, body: body})
	}
	read("charters", "", map[string]string{"machine_id": "mac-01"})
	read("charter", "/charter", map[string]string{"machine_id": "mac-01", "project_id": "project", "version": "0"})
	read("charter-readers", "/readers", map[string]string{"machine_id": "mac-01", "project_id": "project"})
	read("charter-proposals", "/proposals", map[string]string{"machine_id": "mac-01", "project_id": "project"})
	read("charter-conflicts", "/conflicts", map[string]string{"machine_id": "mac-01", "project_id": "project"})
	write := func(word, method, sub string, fields map[string]any) {
		fields["machine_id"], fields["project_id"], fields["idempotency_key"] = "mac-01", "project", "case-"+word
		raw, _ := json.Marshal(fields)
		body := map[string]any{"type": "project-assistants." + word, "session": MachineReplySession, "request": "case-" + word}
		for k, v := range fields {
			body[k] = v
		}
		rows = append(rows, operationCase{word: "project-assistants." + word, method: method, path: path + sub, session: MachineReplySession,
			name: "action:case-" + word, answers: &router{body: charter}, body2: string(raw), body: body})
	}
	write("charter-save", "PUT", "/charter", map[string]any{"expected_version": 0, "text": "Lead plans.", "reason": ""})
	write("charter-restore", "POST", "/restore", map[string]any{"expected_version": 2, "version": 1})
	write("charter-remove", "POST", "/remove", map[string]any{"expected_version": 2})
	write("charter-proposal-apply", "POST", "/proposal-apply", map[string]any{"proposal_id": "cp-one", "expected_version": 1})
	write("charter-proposal-dismiss", "POST", "/proposal-dismiss", map[string]any{"proposal_id": "cp-one"})
	write("charter-change-request", "POST", "/change-request", map[string]any{"text": "Add a review rule."})
	write("charter-conflict-resolve", "POST", "/conflict-resolve", map[string]any{"conflict_id": "cc-one", "action": "follow_charter"})
	write("charter-playbook-save", "PUT", "/playbook", map[string]any{"expected_version": 1, "playbook": map[string]any{"title": "Release", "text": "Tag, then ship.", "bot_ids": []string{"bot-one"}}, "reason": ""})
	write("charter-playbook-remove", "POST", "/playbook-remove", map[string]any{"expected_version": 2, "id": "pb-0123456789abcdef"})
	write("charter-workflow-save", "PUT", "/workflow", map[string]any{"expected_version": 1, "reason": "", "workflow": map[string]any{
		"states":      []map[string]any{{"id": "open", "title": "Open", "bot_id": "", "kind": "start", "note": ""}, {"id": "done", "title": "Done", "bot_id": "", "kind": "done", "note": ""}},
		"transitions": []map[string]any{{"from": "open", "to": "done", "label": "", "kind": "normal"}}}})
	return rows
}

// A Bot's background commands are read-only: the list, and one command's
// output tail within the Shell panel's window.
func projectAssistantCommandOperationCases() []operationCase {
	key := map[string]any{"machine_id": "mac-01", "bot_id": "bot"}
	answer := `{"contract_version":"project-assistants.v1","commands":[]}`
	return []operationCase{
		{word: "project-assistants.commands", method: "GET", path: "/v1/project-assistants/bot/commands", query: map[string]string{"machine_id": "mac-01"},
			session: MachineReplySession, name: "read:case-commands", answers: &router{body: answer},
			body: map[string]any{"type": "project-assistants.commands", "session": MachineReplySession, "request": "case-commands", "key": key}},
		{word: "project-assistants.command-output", method: "GET", path: "/v1/project-assistants/bot/commands/b0run1", query: map[string]string{"machine_id": "mac-01", "bytes": "65536"},
			session: MachineReplySession, name: "read:case-command-output", answers: &router{body: answer},
			body: map[string]any{"type": "project-assistants.command-output", "session": MachineReplySession, "request": "case-command-output", "key": key, "id": "b0run1", "bytes": 65536}},
	}
}
