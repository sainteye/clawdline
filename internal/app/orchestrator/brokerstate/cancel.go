package brokerstate

// Cancellation is who cancelled a task and under which request key.
type Cancellation struct {
	// By is "root:<conversation id>" or "person:<principal>".
	By string `json:"by"`
	// Key is the Idempotency-Key of the request that cancelled it; empty when
	// it carried none, and then no resend is a replay.
	Key string `json:"key,omitempty"`
}
