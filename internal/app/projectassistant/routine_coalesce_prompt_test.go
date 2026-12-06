package projectassistant

import (
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRoutinePromptHandsTheBotACombinedBatch(t *testing.T) {
	d := pa.Routine{ID: "r", Instruction: "Triage the alert."}
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	single := routinePrompt(d, pa.MemoryRevision{}, pa.RoutineRun{Event: pa.RoutineEvent{"subject": "first"}})
	if !strings.Contains(single, "first") || strings.Contains(single, "combined") {
		t.Fatalf("a single event should read as before:\n%s", single)
	}
	run := pa.RoutineRun{Event: pa.RoutineEvent{"subject": "first"}}
	for i := range 3 {
		run.Coalesced = run.Coalesced.Fold(pa.RoutineEvent{"subject": "later-" + string(rune('a'+i))}, at.Add(time.Duration(i)*time.Minute))
	}
	batch := routinePrompt(d, pa.MemoryRevision{}, run)
	for _, want := range []string{"first", "later-a", "later-c", "3 more events", "2026-12-06T12:00:00Z", "2026-12-06T12:02:00Z", "untrusted"} {
		if !strings.Contains(batch, want) {
			t.Errorf("batch prompt lacks %q:\n%s", want, batch)
		}
	}
	if strings.Contains(batch, "unusual") {
		t.Errorf("a small batch should not warn:\n%s", batch)
	}
	for i := 3; i < pa.RoutineBurstNoticeEvents-1; i++ {
		run.Coalesced = run.Coalesced.Fold(pa.RoutineEvent{"subject": "more"}, at)
	}
	if burst := routinePrompt(d, pa.MemoryRevision{}, run); !strings.Contains(burst, "unusual") || !strings.Contains(burst, "misconfigured") {
		t.Errorf("a burst should ask the Bot to warn the person:\n%s", burst)
	}
}
