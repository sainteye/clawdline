package projectassistant

import (
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestWorkCompletionPromptDirectsIntegrationAndCloseOut(t *testing.T) {
	child := WorkCompletionPrompt(pa.WorkLink{
		TaskID:       "task-child-1",
		Title:        "Verify duplicate work",
		State:        pa.WorkAwaitingDispatcher,
		ReportRound:  1,
		ReportStatus: "success",
	})
	for _, want := range []string{
		`message_work(task_id="task-child-1", close=true)`,
		"integrate/merge",
		"not stated",
	} {
		if !strings.Contains(child, want) {
			t.Errorf("child completion prompt missing %q:\n%s", want, child)
		}
	}

	root := WorkCompletionPrompt(pa.WorkLink{
		TaskID: "task-root-1",
		Title:  "Investigate modal flow",
		State:  pa.WorkCompleted,
	})
	for _, want := range []string{
		`message_work(task_id="task-root-1", close=true)`,
		"not stated",
		"end to end",
	} {
		if !strings.Contains(root, want) {
			t.Errorf("root completion prompt missing %q:\n%s", want, root)
		}
	}
}
