package session

import (
	"regexp"
	"strings"
)

// innerRuleRunes are the dashed and dotted glyphs Claude Code uses to divide
// sections inside a permission prompt (command body, warning note) rather than
// drawing its outer frame.
var innerRuleRunes = runeSet("╌╍┄┅┈┉·⋯.")

type questionLine struct {
	text       string
	quoted     bool
	breakAfter bool
}

// claudeAutoBlockCountdown matches Claude Code's live permission countdown
// across any terminal wrap ("in 0:55" or accessible "in about 1 minute"), so
// ticks do not drift MenuFingerprint, MenuRevision, or Confirm.
var claudeAutoBlockCountdown = regexp.MustCompile(
	`Claude Code will automatically block this request\s+in\s+(?:\d+:\d{2}|about\s+\d+\s+(?:minute|minutes|second|seconds)),\s+to\s+avoid\s+holding\s+up\s+an\s+unattended\s+session`,
)

func normalizeClaudeAutoBlockCountdown(s string) string {
	return claudeAutoBlockCountdown.ReplaceAllString(
		s,
		"Claude Code will automatically block this request if unanswered, to avoid holding up an unattended session",
	)
}

func hasLeadingBox(raw string) bool {
	for _, c := range raw {
		if c == ' ' || c == '\t' {
			continue
		}
		return menuBoxes[c]
	}
	return false
}

// isInnerRule is a dashed or dotted divider drawn inside a dialog between its
// title, command body, and warning prose. Plain "..." ellipsis is not one.
func isInnerRule(raw string) bool {
	count := 0
	onlyASCII := true
	for _, c := range raw {
		if c == ' ' || c == '\t' || menuBoxes[c] {
			continue
		}
		if !innerRuleRunes[c] {
			return false
		}
		if c != '.' {
			onlyASCII = false
		}
		count++
	}
	if onlyASCII {
		return count >= 4
	}
	return count >= 3
}

// questionAbove is the prose immediately above a menu's first row. Up to two
// blank rows are padding (Claude Code draws two above "Do you want to proceed?"
// after an auto-block warning) and three are an edge; only prose closed off by
// a frame, a header or a caret is the question — or by the top of the screen
// when `edge` or an inner section divider proves the frame scrolled off. Prose
// on the screen's first line, with no blank row over it, may have lost its
// beginning, and is said with an ellipsis.
func questionAbove(lines []string, optionLine, lowerBound int, edge bool) string {
	if optionLine <= lowerBound {
		return ""
	}
	var collected []questionLine
	blanks := 0
	reach := 40
	closed := false
	cut := false
	sawInnerRule := false
	pendingBreak := false
	for index := optionLine - 1; index >= lowerBound && reach > 0; {
		raw := lines[index]
		text := dialogText(raw)
		if isBoxRule(raw) || isQuestionHeader(text) || hasUnquotedCaret(raw) {
			closed = true
			break
		}
		if isTurnMarker(raw) || isTurnGutter(raw) {
			break
		}
		if isInnerRule(raw) {
			sawInnerRule = true
			blanks = 0
			if len(collected) > 0 {
				pendingBreak = true
			}
			index--
			reach--
			continue
		}
		if text == "" {
			blanks++
			if blanks > 2 {
				break
			}
			if len(collected) > 0 {
				pendingBreak = true
			}
			index--
			reach--
			continue
		}
		blanks = 0
		collected = append(collected, questionLine{
			text:       text,
			quoted:     hasLeadingBox(raw),
			breakAfter: pendingBreak,
		})
		pendingBreak = false
		if index == lowerBound {
			if edge {
				// A blank row above it is the padding under the lost tab bar.
				closed, cut = true, index == 0 || dialogText(lines[index-1]) != ""
				break
			}
			if index == 0 && sawInnerRule {
				closed, cut = true, true
				break
			}
		}
		index--
		reach--
	}
	if !closed || len(collected) == 0 {
		return ""
	}
	rows := make([]questionLine, len(collected))
	for i := range collected {
		rows[i] = collected[len(collected)-1-i]
	}
	hasBreaks := false
	hasQuoteSwitch := false
	for i, r := range rows {
		if r.breakAfter {
			hasBreaks = true
		}
		if i > 0 && rows[i-1].quoted != r.quoted {
			hasQuoteSwitch = true
		}
	}
	var question string
	if !sawInnerRule && !hasBreaks && !hasQuoteSwitch {
		parts := make([]string, len(rows))
		for i, r := range rows {
			parts[i] = r.text
		}
		question = strings.Join(parts, " ")
	} else {
		var b strings.Builder
		seenBreak := false
		for i, r := range rows {
			if i > 0 {
				prev := rows[i-1]
				switch {
				case prev.breakAfter || prev.quoted != r.quoted:
					b.WriteString("\n\n")
					seenBreak = true
				case sawInnerRule && (r.quoted || !seenBreak):
					b.WriteByte('\n')
				default:
					b.WriteByte(' ')
				}
			}
			b.WriteString(r.text)
		}
		question = b.String()
	}
	question = trimSpacesAndNewlines(normalizeClaudeAutoBlockCountdown(question))
	if cut && question != "" {
		question = "… " + question
	}
	return question
}
