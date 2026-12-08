package beatsvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ctrlS is chat:stash in Claude Code's default keybindings.
var ctrlS = []byte{0x13}

// stashMarker is what Claude Code draws above its frame while a stash is held.
// It shares its row with other hints (`Ctrl+Y to paste deleted text · ›
// stashed`), so it is looked for as a suffix of that row.
const stashMarker = "› stashed"

// vimMarkers are the mode lines Claude Code draws when vim mode is on. In
// NORMAL mode a keystroke is a command, and nothing here types at one.
var vimMarkers = []string{"-- INSERT --", "-- NORMAL --", "-- VISUAL --"}

// stashPauses are the looks after the keystroke. Claude Code redraws in tens of
// milliseconds; a second and a half without a change is a keystroke that did
// nothing, not one still on its way.
var stashPauses = []time.Duration{
	50 * time.Millisecond, 100 * time.Millisecond, 150 * time.Millisecond, 200 * time.Millisecond,
	250 * time.Millisecond, 300 * time.Millisecond, 450 * time.Millisecond,
}

// What the look before and after the keystroke found.
const (
	// ComposerStashed is a person's draft moved into Claude Code's stash; it
	// comes back when the notice is submitted.
	ComposerStashed = "stashed"
	// ComposerSuggestion is text in the input line that was never in it: the
	// keystroke left it as it was.
	ComposerSuggestion = "suggestion"
)

// ErrStashWithheld is every reason the keystroke was not sent or its answer was
// not one of the two above. The notice is held, exactly as it was before this
// file existed.
var ErrStashWithheld = errors.New("the composer was not cleared")

// StashShown is whether Claude Code is holding a stash: its marker on a row
// above the composer's input line.
func StashShown(screen string) bool {
	caret, _, _ := brokerstate.ReadComposerDetails(screen, session.AssistantClaude)
	if !caret {
		return false
	}
	lines := strings.Split(screen, "\n")
	input := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if brokerstate.HasCaret(lines[i]) {
			input = i
			break
		}
	}
	for i := input - 1; i >= 0 && i >= input-3; i-- {
		if strings.HasSuffix(strings.TrimSpace(lines[i]), stashMarker) {
			return true
		}
	}
	return false
}

// vimMode is whether the screen shows one of Claude Code's vim mode lines.
func vimMode(screen string) bool {
	for _, m := range vimMarkers {
		if strings.Contains(screen, m) {
			return true
		}
	}
	return false
}

// ComposerHolds is the text of the input line when ReadComposer calls it a
// draft, and "" otherwise.
func ComposerHolds(screen string, assistant session.Assistant) string {
	if brokerstate.ReadComposer(screen, assistant) != outboxsvc.ComposerDraft {
		return ""
	}
	_, _, line := brokerstate.ReadComposerDetails(screen, assistant)
	return brokerstate.ComposerText(line)
}

// StashDraft is the Prepare for a Claude Code root whose composer showed
// `expect` on two looks a hold apart. It writes what it found to *found.
func StashDraft(expect string, found *string) outboxsvc.Prepare {
	return func(ctx context.Context, press func([]byte) error, look func() (string, bool)) error {
		before, ok := look()
		if !ok || vimMode(before) || StashShown(before) ||
			ComposerHolds(before, session.AssistantClaude) != expect {
			return ErrStashWithheld
		}
		if err := press(ctrlS); err != nil {
			return err
		}
		for _, pause := range stashPauses {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pause):
			}
			after, ok := look()
			if !ok {
				continue
			}
			if StashShown(after) && ComposerHolds(after, session.AssistantClaude) != expect {
				*found = ComposerStashed
				return nil
			}
			if ComposerHolds(after, session.AssistantClaude) != expect {
				// Something else moved: somebody typing, a dialog, a turn
				// starting. Not the answer to this question.
				return ErrStashWithheld
			}
		}
		// Unchanged, and the stash never appeared: the input line was empty,
		// and the text in it was drawn there by Claude Code.
		*found = ComposerSuggestion
		return nil
	}
}

// StashReboundIn is whether a Claude Code keybindings file gives ctrl+s, or
// chat:stash, a meaning of the person's own. Either spelling anywhere in it
// counts: reading the file's structure to find a binding that leaves both
// alone would be a parser for a format this daemon does not own, and the cost
// of a false yes is only the hold this file replaced.
func StashReboundIn(keybindings []byte) bool {
	s := strings.ToLower(string(keybindings))
	return strings.Contains(s, "ctrl+s") || strings.Contains(s, "chat:stash")
}
