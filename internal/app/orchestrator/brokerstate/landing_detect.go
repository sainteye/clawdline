package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// LandingEmptyNote is the note an automatic nothing_to_land carries.
const LandingEmptyNote = "recorded by the broker: it declared no writes, its branch carries nothing past " +
	"its base and its checkout holds no change"

// LandingUnopenedNote is the note nothing_to_land carries for a task whose
// tab never opened.
const LandingUnopenedNote = "recorded by the broker: its tab never opened, its branch carries nothing past " +
	"its base and its checkout holds no change"

// TabNeverOpened is a task that failed before any tab was opened for it: no
// assistant ever ran in its checkout, whatever it declared it would write.
// The same evidence reclaim.go reads as "never_opened".
func TabNeverOpened(r Record) bool {
	return r.State == model.StateSpawnFailed && r.ChildTerminalID == "" && r.SpawnedAt.IsZero()
}
