package brokerstate

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// The effect kinds.
const (
	// EffectWorktree makes a task's isolated checkout. Before W2 it was made
	// before the task existed, so a crash between the two left a checkout no
	// record named (G14).
	EffectWorktree = "worktree.add"
	// EffectCloseChild closes the tab a child was given: a spawn_failed
	// child's at once (D11), a finished child's when its linger is over
	// (linger.go). It was run after the verdict with nothing recording that
	// it was owed, so a crash in between left the tab open for good.
	EffectCloseChild = "child.close"
	// EffectPlanReviewDocument records a successful child review on its Board
	// item. The intent is committed with the task settlement, then retried
	// after a crash; the document write is idempotent by task reference.
	EffectPlanReviewDocument = "plan_review.document"
	// EffectMessage types one session's message into another's composer,
	// and answers the request that asked for it (D03).
	EffectMessage = outboxsvc.EffectMessage
	// EffectDeadLetterPush tells the person that a completion notice went
	// unacknowledged through its whole ladder (D24). The Swift app told
	// nobody: a dead letter there was a closeability reason on a row, found
	// only by somebody who already suspected it.
	EffectDeadLetterPush = outboxsvc.EffectDeadLetterPush
	// EffectWaitDelivery types a file wait's request into its owner, or its
	// release into a waiter (waits.go).
	EffectWaitDelivery = "wait.delivery"
	// EffectPauseDelivery asks a Session to park or wake at a safe turn boundary.
	EffectPauseDelivery = "session.pause.delivery"
)

var ErrEffectInsideWrite = outboxsvc.ErrEffectInsideWrite

const (
	StageAccepted     = outboxsvc.StageAccepted
	StageExecuted     = outboxsvc.StageExecuted
	StageDelivered    = outboxsvc.StageDelivered
	StageObserved     = outboxsvc.StageObserved
	StageAcknowledged = outboxsvc.StageAcknowledged
	StageUnknown      = outboxsvc.StageUnknown
)

var (
	Outside       = outboxsvc.Outside
	EffectContext = outboxsvc.EffectContext
	RecordContext = outboxsvc.RecordContext
	refusalAnswer = outboxsvc.RefusalAnswer
)

const (
	EffectLifetime    = outboxsvc.EffectLifetime
	UnattendedPending = outboxsvc.UnattendedPending
	UnattendedStarted = outboxsvc.UnattendedStarted
	// deferredEffectRetryLimit is how long an idempotent effect that explicitly
	// returned deferErr waits before the beat retries it, instead of stalling
	// for the full unattendedStarted crash-recovery window.
	DeferredEffectRetryLimit = 10 * time.Second
)

type EffectResult = outboxsvc.Result

type StoredRefusal = outboxsvc.StoredRefusal

type WorktreeEffect struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Detached   bool   `json:"detached,omitempty"`
}

type CloseChildEffect struct {
	// Backend is empty for tmux — every effect written before iTerm2 tabs
	// were closed is one — and "iterm" for an iTerm2 session, whose id is
	// then Pane.
	Backend  string `json:"backend,omitempty"`
	Pane     string `json:"pane"`
	Session  string `json:"session"`
	NativeID string `json:"native_id,omitempty"`
	CWD      string `json:"cwd,omitempty"`
	// Before is when the task ended, in Unix seconds, for an iTerm2 child:
	// a job still running in its tab is ended as the child's only when it
	// began before then (terminal.Launcher.CloseITermChild). Zero ends none.
	Before           int64  `json:"before,omitempty"`
	WorkConversation string `json:"work_conversation,omitempty"`
}

type MessageEffect = outboxsvc.MessageEffect
