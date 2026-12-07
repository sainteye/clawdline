package squad

import (
	"strings"
)

type LaunchFiles struct {
	PromptPath     string
	CapabilityPath string
	SnapshotPath   string
}

func (f LaunchFiles) PrivateEnv() string {
	return "CLAWDLINE_SQUAD_CAPABILITY_FILE=" + shellQuote(f.CapabilityPath)
}

// LaunchTask is what a launch knows of the work it is started for, so that the
// prompt lists only the role skills that can apply to it.
type LaunchTask struct {
	// Claims are the task's declared writes. Nil is unknown — an interactive
	// Session, or a task that declared none — and every skill is listed.
	Claims []string
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
