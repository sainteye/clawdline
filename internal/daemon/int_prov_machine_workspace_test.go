package daemon

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestMachineSessionRowKeepsPendingRegistrationVisible(t *testing.T) {
	state := t.TempDir()
	s := intProvNew(t, config.Config{Dir: state})

	item := session.Session{ID: "%4", CWD: projects.MachineWorkspace(state),
		Assistant: session.AssistantCodex, Backend: session.BackendTmux}
	row := intProvSnapshotRow(t, s, item).SessionRow
	if !row.MachineScope || row.Coordinator != nil {
		t.Fatalf("unregistered machine row = %+v", row)
	}
	item.CWD = t.TempDir()
	if intProvSnapshotRow(t, s, item).MachineScope {
		t.Fatal("an ordinary Project row was labelled a machine Session")
	}
}
