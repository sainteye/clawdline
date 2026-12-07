package outboxsvc

import (
	"path/filepath"
	"strings"
)

// A milestone handoff's receiver opens with MilestoneHandoffLine, which says
// only that a handoff is being picked up. An assistant that names its
// conversation from its first message (Codex's thread name, Claude's aiTitle)
// then calls every receiver "picking up a milestone handoff". The work it
// continues is in the summary's Goal and Next step, which the daemon has
// already read and validated before opening the receiver — so naming reads
// that same file from the daemon's own record, never a path a line names.

// MilestoneNamingText is what a naming model reads for a milestone handoff:
// the Goal and Next step of the summary its record names. It is false for a
// plain handoff, an unreadable summary, or one with neither section.
func MilestoneNamingText(dir string, milestone bool, limit int, headings []string) (string, bool) {
	if !milestone || dir == "" {
		return "", false
	}
	data, err := ReadBounded(filepath.Join(dir, "handoff.md"), int64(limit)+1)
	if err != nil || len(data) > limit {
		return "", false
	}
	sections := ParseMilestoneSummary(data, headings)
	goal, next := sections["Goal"], sections["Next step"]
	if goal == "" && next == "" {
		return "", false
	}
	var sb strings.Builder
	sb.WriteString("A continuation of earlier work, handed over at a milestone.")
	if goal != "" {
		sb.WriteString("\nGoal: " + goal)
	}
	if next != "" {
		sb.WriteString("\nNext step: " + next)
	}
	return sb.String(), true
}

const MilestoneLineOpening = "You are picking up a Clawdline milestone handoff. Read "
