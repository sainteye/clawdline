package projectassistant

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxRoutinePreviewFieldBytes     = 1024
	MaxRoutineDefinitions           = 1000
	MaxRoutineTickMilliseconds      = 1000
	MaxRoutinePendingPerDefinition  = 1
	MaxRoutineNameBytes             = 200
	MaxRoutineInstructionBytes      = 32000
	MaxRoutineIntervalSeconds       = 31536000
	MaxRoutineTimeoutSeconds        = 86400
	MaxRoutineFinishedRuns          = 1000
	MaxRoutineTriggers              = 20
	MaxRoutineProgressTokens        = 2000
	MaxRoutineEventNameBytes        = 200
	MaxRoutineEventFilters          = 20
	MaxRoutineEventFilterKeyBytes   = 200
	MaxRoutineEventFilterValueBytes = 4000
	MaxRoutineWebhookBodyBytes      = 64 << 10
	MaxRoutineDeliveryIDBytes       = 200
	MaxRoutineGitHubEventNameBytes  = 200
	MaxRoutineWebhookSecretBytes    = 32
	MaxRoutineFollowUps             = 10
	MaxRoutineFollowUpSeconds       = 30 * 24 * 60 * 60
	MaxRoutineFollowUpChain         = 24
	MaxRoutineFollowUpTokens        = 500
	MaxRoutineFollowUpTitleRunes    = 40
	MaxRoutineRetryAttempts         = 3
	MaxRoutineRetryDelaySeconds     = 900
)

// Routine belongs to one source Bot, canonical Project and conversation.
// Legacy interval rows keep their cadence when read or edited.
type Routine struct {
	FollowUp      bool `json:"follow_up,omitempty"`
	FollowUpChain int  `json:"follow_up_chain,omitempty"`
	// Title is the follow-up's plain line for the person; older follow-ups have none.
	Title            string           `json:"title,omitempty"`
	MemoryRevision   int64            `json:"memory_revision,omitempty"`
	ID               string           `json:"id"`
	Key              BotKey           `json:"key"`
	Project          ProjectScope     `json:"project"`
	ConversationID   string           `json:"conversation_id"`
	Name             string           `json:"name"`
	Instruction      string           `json:"instruction"`
	IntervalSeconds  int64            `json:"interval_seconds"`
	Triggers         []RoutineTrigger `json:"triggers,omitempty"`
	NextRuns         []time.Time      `json:"next_runs,omitempty"`
	TimeoutSeconds   int64            `json:"timeout_seconds"`
	Enabled          bool             `json:"enabled"`
	Deleted          bool             `json:"deleted"`
	NextDue          time.Time        `json:"next_due"`
	Progress         string           `json:"progress,omitempty"`
	ProgressRevision int64            `json:"progress_revision,omitempty"`
	// DefinitionVersion records the Version at which editable definition fields
	// (name, instruction, triggers, timeout, enabled, deleted, or webhook hook)
	// last changed. Routine schedule ticks and progress writes advance Version
	// without moving DefinitionVersion, so saving an edit opened before a
	// scheduled fire does not suffer a false pa_stale_version conflict while
	// concurrent definition edits still conflict cleanly. Zero on legacy rows.
	DefinitionVersion int64 `json:"definition_version,omitempty"`
	Version           int64 `json:"version"`
}

// EffectiveDefinitionVersion returns the Version at which editable definition
// fields last changed, falling back to Version for legacy rows written before
// DefinitionVersion existed.
func (r Routine) EffectiveDefinitionVersion() int64 {
	if r.DefinitionVersion > 0 {
		return r.DefinitionVersion
	}
	return r.Version
}

// AdvanceDefinitionVersion bumps Version and anchors DefinitionVersion to the
// new Version because an editable definition field (or enabled/deleted/hook) changed.
func (r *Routine) AdvanceDefinitionVersion() {
	r.Version++
	r.DefinitionVersion = r.Version
}

// AdvanceRuntimeVersion bumps Version for run-state-only progress (such as
// advancing NextDue/NextRuns on a scheduled fire or updating progress text)
// while preserving the existing DefinitionVersion anchor.
func (r *Routine) AdvanceRuntimeVersion() {
	if r.DefinitionVersion == 0 && r.Version > 0 {
		r.DefinitionVersion = r.Version
	}
	r.Version++
}

// DefinitionRevisionMatches reports whether expected represents a snapshot
// whose editable definition fields match the current Routine (including any
// intermediate runtime-only ticks, while rejecting stale or future revisions).
func (r Routine) DefinitionRevisionMatches(expected int64) bool {
	return expected > 0 && expected >= r.EffectiveDefinitionVersion() && expected <= r.Version
}

type RoutineRun struct {
	MemoryRevision   int64        `json:"memory_revision,omitempty"`
	RetryCount       int          `json:"retry_count,omitempty"`
	NotBefore        time.Time    `json:"not_before,omitempty,omitzero"`
	NotStartedProved bool         `json:"not_started_proved,omitempty"`
	DeliveryID       string       `json:"delivery_id,omitempty"`
	Event            RoutineEvent `json:"event,omitzero"`
	// Coalesced holds later deliveries folded into this run while it waited.
	Coalesced      *RoutineCoalesced `json:"coalesced,omitempty"`
	ID             string            `json:"id"`
	RoutineID      string            `json:"routine_id"`
	Source         string            `json:"source"`
	Key            BotKey            `json:"key"`
	Project        ProjectScope      `json:"project"`
	ConversationID string            `json:"conversation_id"`
	TaskID         string            `json:"task_id,omitempty"`
	WorkerBotID    string            `json:"worker_bot_id,omitempty"`
	TurnID         string            `json:"turn_id,omitempty"`
	BindingID      string            `json:"binding_id,omitempty"`
	State          TurnState         `json:"state"`
	Instruction    string            `json:"instruction,omitempty"`
	TimeoutSeconds int64             `json:"timeout_seconds"`
	CreatedAt      time.Time         `json:"created_at"`
	FinishedAt     *time.Time        `json:"finished_at,omitempty"`
	Published      bool              `json:"published"`
}

func ValidateRoutine(r Routine) error {
	if r.FollowUp {
		if r.FollowUpChain < 0 || r.FollowUpChain > MaxRoutineFollowUpChain || r.MemoryRevision < 1 || len(r.Triggers) != 1 || r.Triggers[0].Type != "once" || EstimateRoutineProgressTokens(r.Instruction) > MaxRoutineFollowUpTokens {
			return &Failure{Code: Invalid, Field: "follow_up"}
		}
	} else if r.FollowUpChain != 0 {
		return &Failure{Code: Invalid, Field: "follow_up_chain"}
	}
	if r.Title != "" && (!r.FollowUp || !ValidRoutineFollowUpTitle(r.Title)) {
		return &Failure{Code: Invalid, Field: "follow_up_title"}
	}
	if r.ID == "" || r.Key.MachineID == "" || r.Key.BotID == "" || r.Project.MachineID != r.Key.MachineID || r.Project.ProjectID == "" || r.Project.CanonicalID == "" || r.ConversationID == "" || r.Version < 1 || r.DefinitionVersion < 0 || r.DefinitionVersion > r.Version {
		return &Failure{Code: Invalid, Field: "routine_owner"}
	}
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > MaxRoutineNameBytes || strings.TrimSpace(r.Instruction) == "" || len(r.Instruction) > MaxRoutineInstructionBytes {
		return &Failure{Code: Invalid, Field: "routine_text"}
	}
	if err := ValidateRoutineProgress(r.Progress); err != nil {
		return err
	}
	if r.ProgressRevision < 0 || r.Progress != "" && r.ProgressRevision < 1 {
		return &Failure{Code: Invalid, Field: "routine_progress_revision"}
	}
	if r.TimeoutSeconds < 1 || r.TimeoutSeconds > MaxRoutineTimeoutSeconds {
		return &Failure{Code: Invalid, Field: "routine_interval_timeout"}
	}
	if len(r.Triggers) == 0 {
		if r.IntervalSeconds < 1 || r.IntervalSeconds > MaxRoutineIntervalSeconds || r.NextDue.IsZero() || len(r.NextRuns) != 0 {
			return &Failure{Code: Invalid, Field: "routine_interval_timeout"}
		}
	} else {
		if r.IntervalSeconds != 0 || len(r.Triggers) > MaxRoutineTriggers || len(r.NextRuns) != len(r.Triggers) {
			return &Failure{Code: Invalid, Field: "routine_triggers"}
		}
		for i, trigger := range r.Triggers {
			if err := trigger.Validate(); err != nil {
				return err
			}
			// Hooks are externally driven and have no clock occurrence.
			if r.NextRuns[i].IsZero() && trigger.Type != "once" && trigger.Type != "webhook" && trigger.Type != "event" {
				return &Failure{Code: Invalid, Field: "routine_next_run"}
			}
			if (trigger.Type == "webhook" || trigger.Type == "event") && !r.NextRuns[i].IsZero() {
				return &Failure{Code: Invalid, Field: "routine_next_run"}
			}
			if trigger.Type == "once" && !r.NextRuns[i].IsZero() && !r.NextRuns[i].Equal(time.UnixMilli(trigger.At)) {
				return &Failure{Code: Invalid, Field: "routine_next_run"}
			}
		}
		if !r.NextDue.Equal(earliestRoutineRun(r.NextRuns)) {
			return &Failure{Code: Invalid, Field: "routine_next_due"}
		}
	}
	return nil
}

// AdvanceRoutine advances a legacy elapsed interval, preserving its cadence.
func AdvanceRoutine(r Routine, now time.Time) time.Time {
	if now.Before(r.NextDue) {
		return r.NextDue
	}
	step := time.Duration(r.IntervalSeconds) * time.Second
	return r.NextDue.Add((now.Sub(r.NextDue)/step + 1) * step)
}

// ValidRoutineFollowUpTitle accepts one trimmed line of at most
// MaxRoutineFollowUpTitleRunes characters.
func ValidRoutineFollowUpTitle(title string) bool {
	return title != "" && title == strings.TrimSpace(title) && !strings.ContainsAny(title, "\r\n") && utf8.RuneCountInString(title) <= MaxRoutineFollowUpTitleRunes
}
