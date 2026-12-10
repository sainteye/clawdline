package projectassistants

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestDecisionTraceLogsOnlyIdentifiers(t *testing.T) {
	f := newPAServerFixture(t, true)
	var logged bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })

	post := func(body string, allowed bool) int {
		r := httptest.NewRequest(http.MethodPost, decisionTracePath, strings.NewReader(body))
		r.Host = "127.0.0.1"
		r.Header.Set("Content-Type", "application/json")
		if allowed {
			r.Header.Set("Authorization", "Bearer "+f.local)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w.Code
	}
	good := `{"attempt":"dt-1","phase":"settled","bot_id":"bot-a","offer_id":"decision-abc","option":"decision-2","idempotency_key":"k-1","code":"","ms":812}`
	if got := post(good, true); got != http.StatusNoContent {
		t.Fatalf("a well-formed step answered %d", got)
	}
	want := "bots decision trace: attempt=dt-1 phase=settled bot=bot-a offer=decision-abc option=decision-2 key=k-1 code= ms=812\n"
	if logged.String() != want {
		t.Fatalf("logged %q, want %q", logged.String(), want)
	}
	logged.Reset()
	for name, body := range map[string]string{
		"reply text":    strings.Replace(good, `"code":""`, `"code":"先等 7c4e7ff3"`, 1),
		"unknown step":  strings.Replace(good, `"settled"`, `"typed"`, 1),
		"extra field":   strings.Replace(good, `"ms":812`, `"ms":812,"text":"hi"`, 1),
		"newline split": strings.Replace(good, `"bot-a"`, `"bot-a\nforged"`, 1),
		"too large":     strings.Replace(good, `"dt-1"`, `"`+strings.Repeat("a", maxDecisionTraceBodyBytes)+`"`, 1),
	} {
		if got := post(body, true); got < 400 {
			t.Errorf("%s: answered %d", name, got)
		}
	}
	if got := post(good, false); got != http.StatusUnauthorized {
		t.Errorf("an unauthenticated step answered %d", got)
	}
	if logged.Len() != 0 {
		t.Fatalf("a refused step was logged: %q", logged.String())
	}
}

func TestSendNowLogSanitizesUnvalidatedFields(t *testing.T) {
	f := newPAServerFixture(t, true)
	var logged bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })

	poisonTurn := "turn-1\nforged-line secret text"
	longKey := strings.Repeat("k", maxSafeLogTokenBytes+10)
	body, err := json.Marshal(contract.ProjectAssistantSendNowRequest{
		Command: f.command(pa.SendNowOperation, longKey),
		Fence: contract.ProjectAssistantFence{
			Key:            contract.ProjectAssistantBotKey{MachineID: f.key.MachineID, BotID: f.key.BotID},
			Project:        contract.ProjectAssistantProjectScope{MachineID: f.key.MachineID, ProjectID: "project-a", CanonicalID: "canonical-a", Kind: contract.ProjectAssistantProjectKindRepository},
			ConversationID: "conv-a",
		},
		TurnID: poisonTurn,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/send-now", bytes.NewReader(body))
	r.Host = "127.0.0.1"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.local)
	r.Header.Set("Idempotency-Key", longKey)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)

	out := logged.String()
	if !strings.Contains(out, "bots send-now arrived:") || !strings.Contains(out, "bots send-now returned:") {
		t.Fatalf("expected send-now log lines, got %q", out)
	}
	if strings.Contains(out, "forged-line") || strings.Contains(out, "secret text") || strings.Contains(out, longKey) {
		t.Fatalf("unvalidated request text leaked into daemon log: %q", out)
	}
	if !strings.Contains(out, "turn=sha256:") || !strings.Contains(out, "key=sha256:") {
		t.Fatalf("expected hashed turn and key tokens in log: %q", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 2 {
		t.Fatalf("expected exactly 2 log lines without injection, got %d: %q", len(lines), out)
	}
}
