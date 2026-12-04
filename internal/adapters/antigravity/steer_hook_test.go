//go:build darwin || linux

package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSteerHookServerInjectsAndFiltersSubagents(t *testing.T) {
	var seen []SteerHookRequest
	srv, err := ListenSteerHook(t.TempDir(), func(ctx context.Context, req SteerHookRequest) ([]string, error) {
		seen = append(seen, req)
		if req.ConversationID == "conv-root" && req.InvocationNum >= 1 {
			return []string{"please focus on tests", "skip formatting"}, nil
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Subagent PreInvocation (conversationId != rootConversationId) must not contact server.
	var subOut bytes.Buffer
	RunSteerHook(context.Background(), srv.SocketPath(), strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"conv-sub","rootConversationId":"conv-root","invocationNum":1}`), &subOut)
	if subOut.String() != "{}\n" {
		t.Fatalf("subagent output = %q, want {}\n", subOut.String())
	}
	if len(seen) != 0 {
		t.Fatalf("subagent should not reach server, got %+v", seen)
	}

	// 2. Non-PreInvocation event must not contact server.
	var otherOut bytes.Buffer
	RunSteerHook(context.Background(), srv.SocketPath(), strings.NewReader(`{"hookEventName":"PostInvocation","conversationId":"conv-root","rootConversationId":"conv-root","invocationNum":1}`), &otherOut)
	if otherOut.String() != "{}\n" || len(seen) != 0 {
		t.Fatalf("non-PreInvocation output = %q, seen = %+v", otherOut.String(), seen)
	}

	// 3. Root PreInvocation gets injectSteps with userMessage entries.
	var out bytes.Buffer
	RunSteerHook(context.Background(), srv.SocketPath(), strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"conv-root","rootConversationId":"conv-root","invocationNum":1}`), &out)
	var decoded struct {
		InjectSteps []struct {
			UserMessage string `json:"userMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal output %q: %v", out.String(), err)
	}
	if len(decoded.InjectSteps) != 2 || decoded.InjectSteps[0].UserMessage != "please focus on tests" || decoded.InjectSteps[1].UserMessage != "skip formatting" {
		t.Fatalf("unexpected injectSteps: %+v", decoded.InjectSteps)
	}
	if len(seen) != 1 || seen[0].PeerPID != os.Getpid() || seen[0].ConversationID != "conv-root" || seen[0].InvocationNum != 1 {
		t.Fatalf("unexpected seen request: %+v", seen)
	}

	// 4. After Close, RunSteerHook fails open with "{}\n".
	srv.Close()
	var closedOut bytes.Buffer
	RunSteerHook(context.Background(), srv.SocketPath(), strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"conv-root","invocationNum":1}`), &closedOut)
	if closedOut.String() != "{}\n" {
		t.Fatalf("closed server output = %q, want {}\n", closedOut.String())
	}
}

func TestWriteSteerHooksFilePreservesUnrelatedBlocks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte("{\n  \"other\": {\"Stop\": []}\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteSteerHooksFile(path, "/usr/local/bin/clawdline", "/tmp/steer.sock"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if _, ok := doc["other"]; !ok {
		t.Fatal("unrelated hook block was dropped")
	}
	if !strings.Contains(string(doc[steerHookBlockName]), "provider steer-hook --socket") {
		t.Fatalf("missing steer-hook command in %s", string(doc[steerHookBlockName]))
	}
}

func TestPeerBelongsToProcessSelf(t *testing.T) {
	if !PeerBelongsToProcess(context.Background(), os.Getpid(), os.Getpid()) {
		t.Fatal("expected self PID to match")
	}
	if PeerBelongsToProcess(context.Background(), os.Getpid(), os.Getpid()+999999) {
		t.Fatal("unexpected match for unrelated PID")
	}
}
