//go:build darwin || linux

package sessions

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestSessionTranscriptPeer(t *testing.T) {
	if os.Getenv("CLW_TRANSCRIPT_PEER") != "yes" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	const conversation = "synthetic-http-native"
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "antigravity-acp", "version": "1.4.1"}}
		case "session/new":
			result = map[string]any{"sessionId": conversation}
		case "session/prompt":
			for _, update := range []map[string]any{
				{"sessionUpdate": "tool_call", "toolCallId": "read-fixture", "title": "Running view_file", "kind": "read", "status": "in_progress"},
				{"sessionUpdate": "tool_call_update", "toolCallId": "read-fixture", "rawOutput": strings.Repeat("complete native output 😀\n", 2000), "status": "completed"},
			} {
				if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": conversation, "update": update}}); err != nil {
					t.Fatal(err)
				}
			}
			result = map[string]any{"stopReason": "end_turn"}
		}
		if len(req.ID) != 0 {
			if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestOwnedNativeToolDetailCrossesHTTPBoundary(t *testing.T) {
	t.Setenv("CLW_TRANSCRIPT_PEER", "yes")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp/settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := antigravitysession.New(context.Background(), antigravitysession.Options{Executable: exe, AccountDir: dir, StateDir: filepath.Join(dir, "history"), Args: []string{"-test.run=^TestSessionTranscriptPeer$"}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	s := newMediaTestService(t)
	s.runtime.Media.OwnedHistory = func(session.Assistant) daemonports.SessionOwnedHistory { return h }
	row, err := h.Open(context.Background(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SendProtocol(context.Background(), row, "synthetic input", nil); err != nil {
		t.Fatal(err)
	}
	var tool contract.TranscriptEntry
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		page := s.transcriptPageBeforeProjection(row.ID, row, 200, 0, true, true)
		for _, entry := range page.Entries {
			if entry.Activity != nil && entry.Detail != nil {
				tool = entry
			}
		}
		if tool.Detail != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if tool.Detail == nil {
		t.Fatal("native result never became readable")
	}
	w := httptest.NewRecorder()
	ref := tool.Detail.Reference
	s.transcriptEntryDetail(w, httptest.NewRequest("GET", "/v1/transcript", nil), row.ID, row, "entry-v1:"+ref)
	var answer struct {
		Reference string                   `json:"reference"`
		Entry     contract.TranscriptEntry `json:"entry"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || answer.Reference != ref || answer.Entry.Activity == nil || answer.Entry.Activity.Result != strings.Repeat("complete native output 😀\n", 2000) || answer.Entry.Detail != nil {
		t.Fatalf("native detail did not cross HTTP: %d", w.Code)
	}
	wrong := row
	wrong.ConversationID = "different-native"
	w = httptest.NewRecorder()
	s.transcriptEntryDetail(w, httptest.NewRequest("GET", "/v1/transcript", nil), wrong.ID, wrong, "entry-v1:"+ref)
	if w.Code != 409 {
		t.Fatalf("different native identity accepted: %d", w.Code)
	}
	// Verify ServeTranscript itself enables lazy compaction on tools-v2 for owned Antigravity sessions.
	sWithRow := newMediaTestService(t, row)
	sWithRow.runtime.Media.OwnedHistory = func(session.Assistant) daemonports.SessionOwnedHistory { return h }
	w = httptest.NewRecorder()
	sWithRow.ServeTranscript(w, httptest.NewRequest("GET", "/v1/transcript?session="+row.ID+"&view=tools-v2", nil))
	if w.Code != 200 {
		t.Fatalf("ServeTranscript tools-v2 status=%d body=%s", w.Code, w.Body.String())
	}
	var served contract.TranscriptPage
	if err := json.Unmarshal(w.Body.Bytes(), &served); err != nil {
		t.Fatal(err)
	}
	var foundDetail bool
	for _, entry := range served.Entries {
		if entry.Activity != nil && entry.Detail != nil && entry.Detail.Reference == ref {
			foundDetail = true
		}
	}
	if !foundDetail {
		t.Fatalf("ServeTranscript tools-v2 did not compact owned Antigravity tool output: %+v", served.Entries)
	}
}
