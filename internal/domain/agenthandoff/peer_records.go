package agenthandoff

import (
	"errors"
	"time"
)

var (
	ErrRecordNotFound = errors.New("peer_record_not_found")
	ErrRecordsFull    = errors.New("peer_records_full")
	ErrRecordRevoked  = errors.New("peer_record_revoked")
)

// Pair is installed only after both signatures and displayed fingerprints
// have been checked. LocalPrivateKey is the local X25519 key's raw 32 bytes.
type Pair struct {
	ID                  string    `json:"id"`
	AccountID           string    `json:"account_id"`
	SourceMachineID     string    `json:"source_machine_id"`
	TargetMachineID     string    `json:"target_machine_id"`
	SourcePublicKey     string    `json:"source_public_key"`
	TargetPublicKey     string    `json:"target_public_key"`
	SourceFingerprint   string    `json:"source_fingerprint"`
	TargetFingerprint   string    `json:"target_fingerprint"`
	SourceEncryptionKey string    `json:"source_encryption_key"`
	TargetEncryptionKey string    `json:"target_encryption_key"`
	SourceSignature     string    `json:"source_signature"`
	TargetSignature     string    `json:"target_signature"`
	LocalPrivateKey     []byte    `json:"local_private_key"`
	ExpiresAt           time.Time `json:"expires_at"`
	RevokedAt           time.Time `json:"revoked_at,omitempty"`
}

type PinnedGrant struct {
	ID                   string    `json:"id"`
	PairID               string    `json:"pair_id"`
	Source               Endpoint  `json:"source"`
	Target               Endpoint  `json:"target"`
	SourceKeyFingerprint string    `json:"source_key_fingerprint"`
	AllowMessage         bool      `json:"allow_message"`
	AllowHandoff         bool      `json:"allow_handoff"`
	ExpiresAt            time.Time `json:"expires_at"`
	RevokedAt            time.Time `json:"revoked_at,omitempty"`
}

// InboxItem is a structured peer message or handoff, separate from chat.
// Reading this row alone does not prove that an Agent observed it.
type InboxItem struct {
	Request Request   `json:"request"`
	Body    string    `json:"body"`
	At      time.Time `json:"at"`
	ReadAt  time.Time `json:"read_at,omitempty"`
}

// OutboxItem is source-side evidence only. It never claims target execution.
type OutboxItem struct {
	Request        Request   `json:"request"`
	RelayAccepted  string    `json:"relay_accepted"`
	RelayDelivered string    `json:"relay_delivered"`
	RelayConflict  bool      `json:"relay_conflict,omitempty"`
	At             time.Time `json:"at"`
}

// TaskStartOutboxItem records source-side submission and relay evidence. It
// does not claim that the target machine opened a Session or observed work.
type TaskStartOutboxItem struct {
	Start            TaskStart `json:"start"`
	Frame            []byte    `json:"frame"`
	TargetSessionID  string    `json:"target_session_id,omitempty"`
	TargetGeneration string    `json:"target_generation,omitempty"`
	RelayAccepted    string    `json:"relay_accepted"`
	RelayDelivered   string    `json:"relay_delivered"`
	RelayConflict    bool      `json:"relay_conflict,omitempty"`
	At               time.Time `json:"at"`
}

// RemoteTask is the target machine's local task record. A claimed task whose
// opening is unknown is never started again merely because its sender retries.
type RemoteTask struct {
	Start            TaskStart `json:"start"`
	Body             string    `json:"body"`
	State            string    `json:"state"`
	TargetSessionID  string    `json:"target_session_id,omitempty"`
	TargetGeneration string    `json:"target_generation,omitempty"`
	Result           string    `json:"result,omitempty"`
	At               time.Time `json:"at"`
}

// TaskEventRecord keeps an encrypted outbound frame for exact retry or a
// decrypted inbound body for the owning Agent to read. Relay delivery alone
// never marks the recipient Session as observed.
type TaskEventRecord struct {
	Event           TaskEvent `json:"event"`
	Direction       string    `json:"direction"`
	Body            string    `json:"body,omitempty"`
	Frame           []byte    `json:"frame,omitempty"`
	RelayDelivered  string    `json:"relay_delivered,omitempty"`
	NoticeDelivered bool      `json:"notice_delivered,omitempty"`
	ObservedAt      time.Time `json:"observed_at,omitempty"`
	AcknowledgedAt  time.Time `json:"acknowledged_at,omitempty"`
	At              time.Time `json:"at"`
}

type PeerMachine struct {
	ID             string  `json:"id"`
	KeyFingerprint string  `json:"key_fingerprint"`
	RevokedAt      *string `json:"revoked_at"`
}

type PeerPair struct {
	PairID                string  `json:"pair_id"`
	SourceMachineID       string  `json:"source_machine_id"`
	TargetMachineID       string  `json:"target_machine_id"`
	SourcePublicKey       string  `json:"source_public_key"`
	TargetPublicKey       string  `json:"target_public_key"`
	SourceKeyFingerprint  string  `json:"source_key_fingerprint"`
	TargetKeyFingerprint  string  `json:"target_key_fingerprint"`
	SourceEncryptionKey   string  `json:"source_encryption_key"`
	TargetEncryptionKey   *string `json:"target_encryption_key"`
	SourceOfferSignature  string  `json:"source_offer_signature"`
	TargetAcceptSignature *string `json:"target_accept_signature"`
	AcceptedAt            *string `json:"accepted_at"`
	RevokedAt             *string `json:"revoked_at"`
	ExpiresAt             string  `json:"expires_at"`
}

type PeerPairStart struct {
	TargetMachineID      string `json:"target_machine_id"`
	TargetKeyFingerprint string `json:"target_key_fingerprint"`
	SourceEncryptionKey  string `json:"source_encryption_key"`
	SourceOfferSignature string `json:"source_offer_signature"`
}

type PeerPairAccept struct {
	SourceKeyFingerprint  string `json:"source_key_fingerprint"`
	TargetEncryptionKey   string `json:"target_encryption_key"`
	TargetAcceptSignature string `json:"target_accept_signature"`
}

type PeerGrantCreate struct {
	PairID                    string   `json:"pair_id"`
	SourceSessionID           string   `json:"source_session_id"`
	SourceExecutionGeneration string   `json:"source_execution_generation"`
	TargetSessionID           string   `json:"target_session_id"`
	TargetExecutionGeneration string   `json:"target_execution_generation"`
	Scopes                    []string `json:"scopes"`
	ExpiresAt                 string   `json:"expires_at"`
}

type PeerGrant struct {
	GrantID              string   `json:"grant_id"`
	PairID               string   `json:"pair_id"`
	Source               Endpoint `json:"source"`
	Target               Endpoint `json:"target"`
	SourceKeyFingerprint string   `json:"source_key_fingerprint"`
	Scopes               []string `json:"scopes"`
	CreatedAt            string   `json:"created_at"`
	ExpiresAt            string   `json:"expires_at"`
	RevokedAt            *string  `json:"revoked_at"`
}

type PeerAuthorization struct {
	Authorized           bool   `json:"authorized"`
	SourcePublicKey      string `json:"source_public_key"`
	SourceKeyFingerprint string `json:"source_key_fingerprint"`
	TargetMachineID      string `json:"target_machine_id"`
	GrantID              string `json:"grant_id"`
	ExpiresAt            string `json:"expires_at"`
}

type PeerTaskStartAuthorization struct {
	Authorized           bool   `json:"authorized"`
	SourcePublicKey      string `json:"source_public_key"`
	SourceKeyFingerprint string `json:"source_key_fingerprint"`
	TargetMachineID      string `json:"target_machine_id"`
	PairID               string `json:"pair_id"`
	ExpiresAt            string `json:"expires_at"`
}
