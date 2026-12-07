package projectassistants

import (
	"context"
	"fmt"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLeadSharedMemoryToolAndCloudSettingsUseOneDocument(t *testing.T) {
	f, provider := groupsManagerFixture(t, true)
	groupsManagerDesignateLead(t, f, f.get(t, f.local).Bot)
	paMachineSettingsAnswer(t, paMachineSettingsPut(t, f, f.lan, map[string]any{
		"machine_id": f.key.MachineID, "idempotency_key": "from-cloud", "expected_version": 0,
		"settings": map[string]any{"version": 0, "rules": []any{}, "peer_dispatch_cards": true, "memory": []map[string]any{
			{"id": "first", "text": "Earlier preference", "scope": map[string]any{"all": false, "projects": []string{"synthetic-project"}}},
		}},
	}, "from-cloud"))
	provider.run = func(ctx context.Context, native app.NativeTools) error {
		tool := native.(app.SharedMemoryTools)
		if !tool.SharedMemoryAvailable() {
			return fmt.Errorf("the Lead could not discover the shared memory tool")
		}
		view, err := tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "read"})
		if err != nil || view.Version != 1 || len(view.Memory) != 1 || view.Memory[0].ID != "first" {
			return fmt.Errorf("read missed the Cloud write: %+v, %v", view, err)
		}
		update, err := tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "save", ExpectedVersion: &view.Version, ID: "first", Text: "Revised preference"})
		if err != nil || len(update.Memory) != 1 || update.Memory[0].Scope.All || len(update.Memory[0].Scope.Projects) != 1 {
			return fmt.Errorf("replace lost the Project scope: %+v, %v", update, err)
		}
		added, err := tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "save", ExpectedVersion: &update.Version, ID: "new", Text: "Another preference"})
		if err != nil || len(added.Memory) != 2 || !added.Memory[1].Scope.All {
			return fmt.Errorf("add did not default to all Projects: %+v, %v", added, err)
		}
		_, err = tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "delete", ExpectedVersion: &view.Version, ID: "first"})
		if pa.Code(err) != pa.StaleVersion {
			return fmt.Errorf("stale delete was not refused: %v", err)
		}
		deleted, err := tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "delete", ExpectedVersion: &added.Version, ID: "first"})
		if err != nil || len(deleted.Memory) != 1 || deleted.Memory[0].ID != "new" {
			return fmt.Errorf("delete removed the wrong entry: %+v, %v", deleted, err)
		}
		lang := "zh-Hant"
		_, err = tool.ManageSharedMemory(ctx, app.SharedMemoryRequest{Action: "set_reply_language", ExpectedVersion: &deleted.Version, ReplyLanguage: &lang})
		return err
	}
	paServerOK(t, f.send(t, f.local, "Lead updates the shared settings"))
	fallbackHTTPWait(t, f)
	if err := <-provider.outcome; err != nil {
		t.Fatal(err)
	}
	read := "/v1/project-assistant-shared-settings?machine_id=" + f.key.MachineID
	final := paMachineSettingsAnswer(t, f.request(t, "GET", read, f.readonly, nil))
	if final.Settings.Version != 5 || !final.Settings.PeerDispatchCards || len(final.Settings.Memory) != 1 ||
		final.Settings.Memory[0].Text != "Another preference" || *final.Settings.ReplyLanguage != "zh-Hant" {
		t.Fatalf("the Cloud read missed the Lead's changes: %+v", final)
	}
}
