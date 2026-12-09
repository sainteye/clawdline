package daemon

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestDaemonChildSessionCanClaimItsOwnSecretHandoff(t *testing.T) {
	s := intSessNew(t)
	const (
		rootConv  = "10000000-0000-4000-8000-000000000011"
		childConv = "10000000-0000-4000-8000-000000000012"
	)
	var mu sync.Mutex
	live := []session.Session{
		{ID: "pane-root", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: rootConv, State: session.StateIdle},
		{ID: "pane-child", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: childConv, State: session.StateWorking},
	}
	s.intSessConfigureInventory(app.Inventory{
		Process: intSessProcessFunc(func(context.Context) (session.Inventory, error) {
			mu.Lock()
			defer mu.Unlock()
			rows := append([]session.Session(nil), live...)
			return session.Inventory{Complete: true, Sessions: rows}, nil
		}),
	})
	task := brokerstate.Record{
		ID: "7a5c0000-0000-4000-8000-000000000012", Kind: "custom", Title: "child task",
		Assistant: "codex", State: model.StateBriefed, CreatedAt: time.Now(), ChildTerminalID: "pane-child",
	}
	rawTask, _ := json.Marshal(task)
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(t.Context(), ledger.BrokerRow{
		ID: task.ID, Project: "/p", Assistant: task.Assistant, State: string(task.State),
		CreatedAt: task.CreatedAt, SecretHash: "h", Record: rawTask,
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Verify the child is still rejected by Root-only work ownership checks.
	if _, err := s.broker.LiveRootSession(t.Context(), childConv); err == nil {
		t.Fatal("child unexpectedly passed LiveRootSession")
	}

	createNote := func(source, targetTerminal, key string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"source_conversation": source,
			"target_session":      targetTerminal,
			"kind":                "secret",
			"title":               "Synthetic token",
			"summary":             "Test token",
			"action":              "Hand off the synthetic token.",
			"reason":              "The test tool needs the token.",
		})
		rec := httptest.NewRecorder()
		s.intSessWorkRoute(rec, intSessRequest(http.MethodPost, "/v1/work/v2/agent/human-interventions", string(body), key))
		var out struct {
			Note struct {
				ID string `json:"id"`
			} `json:"note"`
		}
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Note.ID == "" {
			t.Fatalf("create note: %d %s", rec.Code, rec.Body)
		}
		return out.Note.ID
	}

	submitSecret := func(targetConv, noteID, value, key string) {
		t.Helper()
		path := "/v1/work/v2/human-interventions/conversation:" + targetConv + "/" + noteID + "/handoff"
		payload, _ := json.Marshal(map[string]string{"value": value})
		rec := httptest.NewRecorder()
		s.intSessReadRoute(rec, intSessRequest(http.MethodPost, path, string(payload), key))
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), value) {
			t.Fatalf("submit secret: %d %s", rec.Code, rec.Body)
		}
	}

	claimSecret := func(noteID, callerConv, key string) (*httptest.ResponseRecorder, string) {
		t.Helper()
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		nonce := []byte("0123456789abcdef0123456789abcdef")
		received := make(chan string, 1)
		go func() {
			_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
			conn, err := listener.Accept()
			if err != nil {
				received <- ""
				return
			}
			defer conn.Close()
			presented := make([]byte, 32)
			if _, err := io.ReadFull(conn, presented); err != nil || string(presented) != string(nonce) {
				received <- "bad nonce"
				return
			}
			var size [4]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				received <- "bad size"
				return
			}
			val := make([]byte, binary.BigEndian.Uint32(size[:]))
			if _, err := io.ReadFull(conn, val); err != nil {
				received <- "bad value"
				return
			}
			_, _ = conn.Write([]byte{1})
			received <- string(val)
		}()
		claimBody := fmt.Sprintf(`{"conversation_id":%q,"callback_port":%d,"nonce":%q}`,
			callerConv, listener.Addr().(*net.TCPAddr).Port, base64.RawURLEncoding.EncodeToString(nonce))
		rec := httptest.NewRecorder()
		s.intSessWorkRoute(rec, intSessRequest(http.MethodPost, "/v1/work/v2/agent/human-interventions/"+noteID+"/claim", claimBody, key))
		if rec.Code != http.StatusOK {
			return rec, ""
		}
		select {
		case got := <-received:
			return rec, got
		case <-time.After(2 * time.Second):
			t.Fatal("callback did not arrive")
			return rec, ""
		}
	}

	// 1. Child creates a secret Note on itself, person submits, Root cannot steal it, Child claims once.
	childNote := createNote(childConv, "pane-child", "create-child-note")
	const childSecret = "SAFE_CHILD_SECRET_FIXTURE"
	submitSecret(childConv, childNote, childSecret, "submit-child-secret")

	if denied, _ := claimSecret(childNote, rootConv, "root-steal"); denied.Code != http.StatusNotFound || intSessCodeOf(t, denied) != "secret_handoff_unavailable" {
		t.Fatalf("root claiming child secret: %d %s", denied.Code, denied.Body)
	}
	claimed, got := claimSecret(childNote, childConv, "child-claim")
	if claimed.Code != http.StatusOK || got != childSecret || strings.Contains(claimed.Body.String(), childSecret) || claimed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("child claim failed: status=%d body=%s got=%q", claimed.Code, claimed.Body, got)
	}
	if again, _ := claimSecret(childNote, childConv, "child-claim-again"); again.Code != http.StatusConflict || intSessCodeOf(t, again) != "secret_handoff_unavailable" {
		t.Fatalf("second child claim: %d %s", again.Code, again.Body)
	}

	// 2. Child cannot claim a secret Note addressed to Root.
	rootNote := createNote(rootConv, "pane-root", "create-root-note")
	submitSecret(rootConv, rootNote, "SAFE_ROOT_SECRET_FIXTURE", "submit-root-secret")
	if denied, _ := claimSecret(rootNote, childConv, "child-steal-root"); denied.Code != http.StatusNotFound || intSessCodeOf(t, denied) != "secret_handoff_unavailable" {
		t.Fatalf("child claiming root secret: %d %s", denied.Code, denied.Body)
	}

	// 3. Child still fails closed with secret_handoff_target_changed if its terminal changes.
	movedNote := createNote(childConv, "pane-child", "create-child-moved")
	submitSecret(childConv, movedNote, "SAFE_MOVED_SECRET_FIXTURE", "submit-child-moved")
	mu.Lock()
	live[1].ID = "pane-child-other"
	mu.Unlock()
	if moved, _ := claimSecret(movedNote, childConv, "child-claim-moved"); moved.Code != http.StatusConflict || intSessCodeOf(t, moved) != "secret_handoff_target_changed" {
		t.Fatalf("moved child terminal claim: %d %s", moved.Code, moved.Body)
	}
}
