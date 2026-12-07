package projectassistants

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Saving "Manage the team" goes to /team-settings; tools changed in the same
// save travel with it, and an empty list there turns every tool off.
func TestTeamSettingsCarryTheBotTools(t *testing.T) {
	f := newPAHTTPFixture(t)
	f.create(t)
	f.handler = newProjectAssistantGroupsHTTP(projectAssistantHTTPOptions{Service: f.service, MachineID: f.key.MachineID,
		Status: func(context.Context) (pa.SourceStatus, error) { return f.source, nil }})
	send := func(version int, tools string) (int, string) {
		req := contract.ProjectAssistantTeamSettingsRequest{Command: f.command(pa.EditOperation), Settings: contract.ProjectAssistantTeamEditSettings{ExpectedVersion: int64(version), Name: "Edited Bot", Appearance: f.createRequest().Settings.Appearance, ManageTeam: true}}
		req.Command.IdempotencyKey = fmt.Sprintf("team-tools-%d", version)
		raw, _ := json.Marshal(req)
		raw = []byte(strings.Replace(string(raw), `"settings":{`, `"settings":{"tools":`+tools+`,`, 1))
		w := f.request(t, http.MethodPost, "/v1/project-assistants/bot-a/team-settings", json.RawMessage(raw))
		return w.Code, w.Body.String()
	}
	if code, body := send(1, `["discovery"]`); code != http.StatusOK || !strings.Contains(body, `"tools":["discovery"]`) {
		t.Fatalf("manage_team and tools in one save: %d %s", code, body)
	}
	if code, body := send(2, `[]`); code != http.StatusOK || !strings.Contains(body, `"tools":[]`) {
		t.Fatalf("an empty list turns tools off: %d %s", code, body)
	}
}
