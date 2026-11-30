package projectassistant

import (
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// logSlowSubmit records where an admission spent its time when it took
// longer than the write budget: waiting for the Bot's actor, the local
// capability check, or the rest of admission. Admission is one durable
// write, so a person waiting longer sees "Sending…" with no reason. Only
// durations and the command key are logged, never message content.
func logSlowSubmit(idempotencyKey string, lockWait, capabilities, admission time.Duration) {
	budget := time.Duration(capacity.MaximumBotWriteMilliseconds) * time.Millisecond
	if lockWait+admission < budget {
		return
	}
	log.Printf("project assistant: slow admission; key=%s actor_wait_ms=%d capabilities_ms=%d admission_ms=%d",
		idempotencyKey, lockWait.Milliseconds(), capabilities.Milliseconds(), admission.Milliseconds())
}
