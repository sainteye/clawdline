package projectassistant

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Message search finds what the person and their Bots said to each other.
// Only those two kinds of message are searched: Clawdline notices, work
// reports, Bot-to-Bot requests and process steps are what made a broad search
// noisy, and a background worker's brief was written by a Bot, not the person.
// Matching is a substring test after ASCII case folding, so a two-character
// Chinese word matches as reliably as an English one; a tokenizer that needs
// three characters (FTS5 trigram) would miss it.

// MinMessageSearchRunes is the shortest query searched. One character matches
// nearly every message, which is noise rather than an answer.
const MinMessageSearchRunes = 2

// MaxMessageSearchQueryBytes bounds one query.
const MaxMessageSearchQueryBytes = 200

// MaxMessageSearchTerms bounds the words of one query; every word must occur.
const MaxMessageSearchTerms = 4

// MaxMessageSearchRows bounds the matching messages one search reads, newest
// first. Counts beyond it are reported as truncated rather than exact.
const MaxMessageSearchRows = 400

// MaxMessageSearchBotHits is how many matching messages one Bot shows in a
// search across Bots; the rest are counted.
const MaxMessageSearchBotHits = 3

// MaxMessageSearchFindHits bounds the matches a search within one Bot's
// conversation returns for stepping through them.
const MaxMessageSearchFindHits = 200

// MessageSearchSnippetRunes is the length of the text shown around a match.
const MessageSearchSnippetRunes = 90

// messageSearchLead is how many characters before the match a snippet keeps.
const messageSearchLead = 12

type MessageSearchQuery struct {
	MachineID string
	// BotID limits the search to one Bot's current conversation.
	BotID string
	Query string
}

type MessageSearchHit struct {
	MessageID string
	Seq       int64
	Kind      MessageKind
	At        time.Time
	Snippet   string
}

type MessageSearchBot struct {
	Key BotKey
	// Count is the number of matches read for this Bot; with Truncated it is
	// a lower bound.
	Count int
	Hits  []MessageSearchHit
}

type MessageSearchResult struct {
	Terms     []string
	Bots      []MessageSearchBot
	Truncated bool
}

// MessageSearchTerms validates a query and returns its folded words.
func MessageSearchTerms(query string) ([]string, error) {
	if len(query) > MaxMessageSearchQueryBytes || !utf8.ValidString(query) || strings.ContainsFunc(query, unicode.IsControl) {
		return nil, &Failure{Code: Invalid, Field: "query"}
	}
	terms := strings.Fields(FoldMessageSearch(query))
	runes := 0
	for _, t := range terms {
		runes += utf8.RuneCountInString(t)
	}
	if len(terms) == 0 || runes < MinMessageSearchRunes || len(terms) > MaxMessageSearchTerms {
		return nil, &Failure{Code: Invalid, Field: "query"}
	}
	return terms, nil
}

// FoldMessageSearch folds ASCII letters only, exactly as SQLite's lower()
// does, so the stored text and the query are folded alike.
func FoldMessageSearch(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// MessageSearchSnippet returns the part of text around the first term found,
// on one line, with Markdown emphasis and code marks removed.
func MessageSearchSnippet(text string, terms []string) string {
	plain := strings.Join(strings.Fields(stripMessageMarks(text)), " ")
	if snippet, ok := snippetAround(plain, terms); ok {
		return snippet
	}
	// A term that contained a removed mark is still found in the raw text.
	raw := strings.Join(strings.Fields(text), " ")
	snippet, _ := snippetAround(raw, terms)
	return snippet
}

func snippetAround(text string, terms []string) (string, bool) {
	folded := []rune(FoldMessageSearch(text))
	runes := []rune(text)
	at, found := -1, false
	for _, t := range terms {
		if i := runeIndex(folded, []rune(t)); i >= 0 && (at < 0 || i < at) {
			at, found = i, true
		}
	}
	if at < 0 {
		at = 0
	}
	start := max(0, at-messageSearchLead)
	end := min(len(runes), start+MessageSearchSnippetRunes)
	if end-start < MessageSearchSnippetRunes {
		start = max(0, end-MessageSearchSnippetRunes)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + strings.TrimLeft(out, " ")
	}
	if end < len(runes) {
		out = strings.TrimRight(out, " ") + "…"
	}
	return out, found
}

func runeIndex(haystack, needle []rune) int {
	if len(needle) == 0 {
		return -1
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

var messageMarks = strings.NewReplacer("```", " ", "**", "", "__", "", "`", "")

func stripMessageMarks(text string) string {
	lines := strings.Split(messageMarks.Replace(text), "\n")
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		for _, prefix := range []string{"> ", "- ", "* "} {
			trimmed = strings.TrimPrefix(trimmed, prefix)
		}
		if heading := strings.TrimLeft(trimmed, "#"); heading != trimmed && strings.HasPrefix(heading, " ") {
			trimmed = strings.TrimLeft(heading, " ")
		}
		lines[i] = trimmed
	}
	return strings.Join(lines, "\n")
}
