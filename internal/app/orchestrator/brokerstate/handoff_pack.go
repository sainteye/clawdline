package brokerstate

// HandoffInput is what the Board knows about an in-flight item that is being
// moved to a new Session: everything the broker cannot read from its own task
// records. It never travels over the wire; it rides on a RootAssignmentRequest
// under `json:"-"` so the request's digest is the one it always had.
type HandoffInput struct {
	ItemID string
	Title  string
	Phase  string
	// OpenSteps are the item's steps not yet done, in order.
	OpenSteps []string
	// PreviousSession is the conversation that owned the item until now.
	PreviousSession string
	// LastMessage is that Session's last assistant message as the daemon read
	// it from its transcript; LastMessageUnread says why it could not be read.
	// Exactly one is set: unknown is not empty.
	LastMessage       string
	LastMessageUnread string
}
