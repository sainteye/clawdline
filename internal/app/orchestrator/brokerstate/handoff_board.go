package brokerstate

// HandoffSessionBoards records the active memberships captured at admission
// and the receiver execution observed before the first keystroke.
type HandoffSessionBoards struct {
	Project      string   `json:"project"`
	From         string   `json:"from"`
	Boards       []string `json:"boards"`
	Conversation string   `json:"conversation,omitempty"`
	PID          int      `json:"pid,omitempty"`
	ProcessStart int64    `json:"process_start,omitempty"`
}
