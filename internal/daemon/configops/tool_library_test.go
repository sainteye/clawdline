package configops

import (
	"context"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/toollibrary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToolLibraryMachineScopeIsLimitedToItsOperations(t *testing.T) {
	f := newStoreFixture(t)
	token, err := f.gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/v1/tool-library", http.StatusBadRequest},
		{"/v1/tool-library/prepare", http.StatusBadRequest},
		{"/v1/tool-library/other", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757"+tc.path, strings.NewReader("{}"))
		req.Header.Set("X-Clawdline-Orchestrator", token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body)
		}
	}
}

func TestToolLibraryAuthorizationPersistenceAndReplay(t *testing.T) {
	f := newStoreFixture(t)
	if status, _ := f.ask("GET", "/v1/tool-library", "", "", ""); status != 401 {
		t.Fatalf("unauthed %d", status)
	}
	status, body := f.ask("GET", "/v1/tool-library", f.readOnly, "", "")
	if status != 200 || !strings.Contains(body, "mattpocock--skills") {
		t.Fatalf("read %d %s", status, body)
	}
	p := toollibrary.Recommendations().Projects[0]
	request, _ := json.Marshal(map[string]any{"expected_version": 0, "project": p})
	if status, _ = f.ask("POST", "/v1/tool-library", f.readOnly, string(request), "save"); status != 403 {
		t.Fatalf("reader write %d", status)
	}
	if status, _ = f.ask("POST", "/v1/tool-library", f.sender, string(request), ""); status != 400 {
		t.Fatalf("keyless %d", status)
	}
	status, first := f.ask("POST", "/v1/tool-library", f.sender, string(request), "save")
	if status != 200 {
		t.Fatalf("save %d %s", status, first)
	}
	status, again := f.ask("POST", "/v1/tool-library", f.sender, string(request), "save")
	if status != 200 || again != first {
		t.Fatalf("replay %d %s", status, again)
	}
	if status, _ = f.ask("POST", "/v1/tool-library", f.sender, string(request), "new-save"); status != 409 {
		t.Fatalf("lost update %d", status)
	}
	status, body = f.ask("GET", "/v1/tool-library", f.readOnly, "", "")
	if status != 200 {
		t.Fatal(status, body)
	}
	var result struct {
		Version int64                 `json:"version"`
		Saved   []toollibrary.Project `json:"saved"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.Version != 1 || len(result.Saved) != 1 {
		t.Fatalf("saved state: %s %v", body, err)
	}
	if status, body = f.ask("POST", "/v1/tool-library/prepare", f.sender, `{"session":"missing","conversation":"missing","task":"Review","mode":"task"}`, "prepare"); status == 200 {
		t.Fatal("prepared nonexistent session", body)
	}
}

func TestToolPreparationPinsConversation(t *testing.T) {
	f := newStoreFixture(t)
	row := session.Session{ID: "%tools", Backend: session.BackendTmux, Assistant: session.AssistantClaude, ConversationID: "00000000-0000-4000-8000-000000000777", CWD: t.TempDir(), State: session.StateIdle}
	f.runtime.FindSession = func(_ context.Context, id string) (session.Session, error) {
		if id == row.ID {
			return row, nil
		}
		return session.Session{}, app.Refusal{Code: "session_not_found", RawDetail: true}
	}
	project := toollibrary.Recommendations().Projects[0]
	input := map[string]any{"project_id": project.ID, "skill_id": project.Skills[0].ID, "task": "Review architecture", "mode": "task", "session": row.ID, "conversation": row.ConversationID}
	raw, _ := json.Marshal(input)
	status, body := f.ask("POST", "/v1/tool-library/prepare", f.sender, string(raw), "prepare-valid")
	if status != 200 {
		t.Fatalf("prepare %d %s", status, body)
	}
	var prepared toollibrary.Prepared
	if err := json.Unmarshal([]byte(body), &prepared); err != nil || !strings.Contains(prepared.Prompt, project.Commit) || prepared.Task != "Review architecture" {
		t.Fatalf("prepared: %s %v", body, err)
	}
	input["project_id"] = "google-research--harness2"
	input["skill_id"] = ""
	input["locale"] = "zh-Hant-TW"
	raw, _ = json.Marshal(input)
	status, body = f.ask("POST", "/v1/tool-library/prepare", f.sender, string(raw), "prepare-framework")
	if status != 200 {
		t.Fatalf("framework prepare %d %s", status, body)
	}
	if err := json.Unmarshal([]byte(body), &prepared); err != nil || prepared.Skill != nil || prepared.Project.IntegrationKind != "framework" || !strings.Contains(prepared.Prompt, "獨立驗收") || !strings.Contains(prepared.Prompt, prepared.Project.Commit) {
		t.Fatalf("framework preparation: %s %v", body, err)
	}
	input["project_id"] = "greensock--gsap-skills"
	input["skill_id"] = "greensock--gsap-skills--gsap-react"
	input["locale"] = "en"
	raw, _ = json.Marshal(input)
	status, body = f.ask("POST", "/v1/tool-library/prepare", f.sender, string(raw), "prepare-gsap-skills")
	if status != 200 {
		t.Fatalf("GSAP skills prepare %d %s", status, body)
	}
	if err := json.Unmarshal([]byte(body), &prepared); err != nil || prepared.Skill == nil || prepared.Skill.Path != "skills/gsap-react/SKILL.md" || prepared.Project.CategoryID != "animation" || !strings.Contains(prepared.Prompt, "GSAP Standard No Charge License") {
		t.Fatalf("GSAP skills preparation: %s %v", body, err)
	}
	input["conversation"] = "another-conversation"
	raw, _ = json.Marshal(input)
	if status, body = f.ask("POST", "/v1/tool-library/prepare", f.sender, string(raw), "prepare-stale"); status != 409 {
		t.Fatalf("stale %d %s", status, body)
	}
}
