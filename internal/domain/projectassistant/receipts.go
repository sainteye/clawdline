package projectassistant

type EffectState string

const (
	EffectAccepted  EffectState = "accepted"
	EffectExecuting EffectState = "executing"
	EffectUnknown   EffectState = "unknown"
	EffectDelivered EffectState = "delivered"
	EffectObserved  EffectState = "observed"
	EffectRead      EffectState = "read"
	EffectFailed    EffectState = "failed"
)

type Operation string

const (
	CreateOperation         Operation = "create"
	EditOperation           Operation = "edit"
	UploadOperation         Operation = "upload"
	RenameArtifactOperation Operation = "rename-artifact"
	SendOperation           Operation = "send"
	StopOperation           Operation = "stop"
	SendNowOperation        Operation = "send_now"
	QueueEditOperation      Operation = "queue_edit"
	RuleRemoveOperation     Operation = "rule_remove"
	DeleteOperation         Operation = "delete"
	VisibilityOperation     Operation = "visibility"
	AnswerOperation         Operation = "answer"
	ReadOperation           Operation = "read"
	ObserveOperation        Operation = "observe"
	ForgetOperation         Operation = "forget"
	MemorySaveOperation     Operation = "memory_save"
	DispatchOperation       Operation = "dispatch"
)

type Command struct {
	Key            BotKey    `json:"key"`
	Operation      Operation `json:"operation"`
	IdempotencyKey string    `json:"idempotency_key"`
	// SHA-256 of the canonical validated command, excluding transport metadata.
	ContentHash     string `json:"content_hash"`
	ClientAttemptID string `json:"client_attempt_id,omitempty"`
}
type Receipt struct {
	Command    Command     `json:"command"`
	ID         string      `json:"id"`
	State      EffectState `json:"state"`
	ResourceID string      `json:"resource_id"`
	EventSeq   int64       `json:"event_seq"`
	// SupplementTurnID links a source Bot's send receipt to the input
	// admitted in the recipient's conversation.
	SupplementTurnID   string             `json:"supplement_turn_id,omitempty"`
	SupplementDelivery BotMessageDelivery `json:"supplement_delivery,omitempty"`
}
