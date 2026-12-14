package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// attemptPrompt is the text sent for the turn and the handoff a fresh or
// fallback session opens with.
func attemptPrompt(s *attemptStart, filtered pa.ContextSnapshot) (string, *SessionHandoff, error) {
	var handoff *SessionHandoff
	if !s.resume && !s.isolatedRoutine {
		var err error
		handoff, err = newSessionHandoffForAgent(s.export, s.turn, filtered, s.effective.Agent)
		if err != nil {
			return "", nil, err
		}
	}
	text := previousCommandNotice(s, filtered.Memory) + s.input.Text
	if s.roleChanged {
		role := "You are now an ordinary Bot. Your previous lead role has ended."
		if s.bot.Lead {
			role = pa.LeadBrief
		}
		text = "<agent_profile_update>" + role + "</agent_profile_update>\n\n" + text
	}
	if s.carryKind != "" && !s.isolatedRoutine {
		kind, after := s.carryKind, s.carryAfter
		if !s.resume {
			kind, after = "recap", 0
		}
		var prefix string
		var err error
		handoff, prefix, err = fallbackOpening(s.export, s.turn, filtered, s.effective.Agent, s.fromAgent, kind, after)
		if err != nil {
			return "", nil, err
		}
		text = prefix + text
	} else if s.resume && !s.isolatedRoutine && s.turn.Room == nil && s.turn.Origin != pa.CompactOrigin && !pa.RestartRecoveryQueued(s.turn) && pa.RestartSourceTurn(s.turn) == "" {
		catchUp, err := resumedChatCatchUp(s.export, s.turn, s.binding, filtered.Memory)
		if err != nil {
			return "", nil, err
		}
		if catchUp != "" {
			text = catchUp + "\n" + text
		}
	}
	// The check follows whatever charter text this prompt or the session
	// already holds; it never repeats the text.
	check := ""
	if s.charterCheck {
		check = pa.CharterCheck(s.charterVersion)
	}
	switch {
	case handoff == nil && s.charterChanged && !s.memoryChanged && !s.compacted:
		// A memory update or compaction redelivery already repeats the
		// whole context, charter included.
		text = pa.CharterUpdate(s.charterVersion, s.charterText) + check + text
	default:
		// An isolated routine opens without a handoff; sendAttemptPrompt
		// delivers the charter, shared memory and Bot memory once via
		// OpeningMemory on filtered.Text.
		text = check + text
	}
	return text, handoff, nil
}

func (ar *attemptRunner) claimAttemptHandoff(ctx context.Context, s *attemptStart, handoff *SessionHandoff) error {
	if handoff == nil {
		return runtimeFailure(pa.ContextStale, "handoff_native_opening")
	}
	if err := s.handoffCheck(ctx); err != nil {
		return err
	}
	handoffs, ok := resolveHandoffs(ar.o.Handoffs)
	if !ok {
		return runtimeFailure(pa.Unsupported, "handoff_card")
	}
	text, err := handoffs.ClaimHandoffText(ctx, *s.handoffCard)
	if err != nil {
		return err
	}
	if err = s.handoffCheck(ctx); err != nil {
		return err
	}
	handoff.editedSummary = &text
	return nil
}
