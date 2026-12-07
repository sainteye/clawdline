package brokerstate

import (
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// Stall is what the broker did about a child that sat idle after its briefing.
type Stall struct {
	// NudgedAt is when the one nudge was recorded, just before it was typed.
	NudgedAt time.Time `json:"nudged_at,omitempty"`
	// NudgeError is why typing it failed, when it did. The nudge is not tried
	// again: at most one per task, and the report follows either way.
	NudgeError string `json:"nudge_error,omitempty"`
	// ReportedAt is when the broker decided to tell the root. It is written
	// before the settlement, so a settlement a crash interrupted is finished
	// by the next pass rather than judged again.
	ReportedAt time.Time `json:"reported_at,omitempty"`
}

// Stalled reports whether the broker ended this task because its child sat
// idle after its briefing.
func (r Record) Stalled() bool {
	return r.Stall != nil && !r.Stall.ReportedAt.IsZero()
}

// Briefing is how far typing the briefing got, as the child's screen showed.
type Briefing struct {
	// ShownAt is when the briefing was seen arriving in the input line.
	ShownAt time.Time `json:"shown_at,omitempty"`
	// EnteredAt is when the send pressed Enter on it.
	EnteredAt time.Time `json:"entered_at,omitempty"`
	// HeldSince is when the composer was first seen still holding it after
	// Enter: by the send itself, or by a beat's reading.
	HeldSince time.Time `json:"held_since,omitempty"`
	// Enters is how many times the beat pressed Enter on it, LastEnterAt
	// when it last did, and EnterError why the last press failed.
	Enters      int       `json:"enters,omitempty"`
	LastEnterAt time.Time `json:"last_enter_at,omitempty"`
	EnterError  string    `json:"enter_error,omitempty"`
	// CoveredAt is when a dialog was first seen over the held briefing, and
	// ResumedAt when a daemon that started after it was held first read it
	// held. Both only explain the verdict; neither ends anything.
	CoveredAt time.Time `json:"covered_at,omitempty"`
	ResumedAt time.Time `json:"resumed_at,omitempty"`
}

// SpawnErrorOf is what a failed briefing writes as the task's SpawnError.
// A briefing held in the composer after Enter (terminal.HeldAfterEnter) is
// no failure to open the child: Briefing.HeldSince records it and the beat
// presses it, and a SpawnError left behind would outlive a child that then
// signs, read as its failure reason (detached_pairing.go, schedules.go).
func SpawnErrorOf(err error) string {
	var held terminal.HeldAfterEnter
	if errors.As(err, &held) {
		return ""
	}
	return err.Error()
}

// BriefingStages is what typing the briefing answered, as stages: nil when
// the send never saw it arrive (terminal.Unsubmitted, or any other failure),
// shown and entered when it was submitted, and held as well when the composer
// kept it through every Enter (terminal.HeldAfterEnter).
func BriefingStages(err error, now time.Time) *Briefing {
	var held terminal.HeldAfterEnter
	switch {
	case err == nil:
		return &Briefing{ShownAt: now, EnteredAt: now}
	case errors.As(err, &held):
		return &Briefing{ShownAt: now, EnteredAt: now, HeldSince: now}
	}
	return nil
}
