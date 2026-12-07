package ledger

import (
	"time"
)

// PauseRow is the receiver's durable coordination receipt. Delivery is never
// confused with observation or the receiver's safe-point acknowledgement.
type PauseRow struct {
	Target, ID, Requester, Reason, WakeCondition string
	AcceptedAt, DeliveredAt, ObservedAt, SafeAt  time.Time
	WakeRequestedAt, WakeDeliveredAt, ResumedAt  time.Time
	DeliveryError, WakeError                     string
}
