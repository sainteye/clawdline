package workv2

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// ValidateText checks title and description bounds for Work v2 items.
func ValidateText(title, description string) error {
	switch {
	case len(title) > TitleLimit:
		return policyErr(http.StatusBadRequest, "invalid_title", "Title is at most 240 characters.")
	case len(description) > DescriptionLimit:
		return policyErr(http.StatusRequestEntityTooLarge, "description_too_large", "Description is at most 64 KiB.")
	}
	return nil
}

// ValidateAcceptance checks UTF-8 validity and size bounds for acceptance criteria.
func ValidateAcceptance(criteria string) error {
	switch {
	case len(criteria) > DescriptionLimit:
		return policyErr(http.StatusRequestEntityTooLarge, "acceptance_too_large", "Acceptance criteria are at most 64 KiB.")
	case !utf8.ValidString(criteria):
		return policyErr(http.StatusBadRequest, "invalid_acceptance", "Acceptance criteria must be valid UTF-8 Markdown.")
	}
	return nil
}

// AllowedReferenceMediaType reports whether a reference image MIME type is accepted.
func AllowedReferenceMediaType(mediaType string) bool {
	return mediaType == MediaTypePNG || mediaType == MediaTypeJPEG
}

// FormatPlanReviewDocument turns a task's raw JSON review payload into the
// persisted plan_review document title and UTF-8 safe bounded Markdown/JSON body.
func FormatPlanReviewDocument(rawReview json.RawMessage) (string, string) {
	if len(rawReview) == 0 {
		return PlanReviewTitle, ""
	}
	var review struct {
		Verdict string `json:"verdict"`
	}
	title := PlanReviewTitle
	if json.Unmarshal(rawReview, &review) == nil && review.Verdict != "" && len(review.Verdict) <= 64 {
		title += ": " + review.Verdict
	}
	var body bytes.Buffer
	if json.Indent(&body, rawReview, "", "  ") != nil {
		body.Write(rawReview)
	}
	if body.Len() <= DescriptionLimit {
		return title, body.String()
	}
	const notice = "\n\n[Review receipt truncated; see the referenced task for the full review.]"
	cut := DescriptionLimit - len(notice)
	for cut > 0 && !utf8.Valid(body.Bytes()[:cut]) {
		cut--
	}
	return title, string(body.Bytes()[:cut]) + notice
}

// DescriptionStepTitles extracts top-level Markdown bullet/numbered checklist
// titles from an item description when at least two items are present.
func DescriptionStepTitles(description string) []string {
	titles := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(description, "\r\n", "\n"), "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		start := -1
		if len(line) >= 2 && strings.ContainsRune("-*+", rune(line[0])) && (line[1] == ' ' || line[1] == '\t') {
			start = 2
		} else {
			i := 0
			for i < len(line) && line[i] >= '0' && line[i] <= '9' {
				i++
			}
			if i > 0 && i+1 < len(line) && (line[i] == '.' || line[i] == ')') && (line[i+1] == ' ' || line[i+1] == '\t') {
				start = i + 2
			}
		}
		if start < 0 {
			continue
		}
		title := strings.TrimSpace(line[start:])
		if title == "" {
			continue
		}
		if len(title) > TitleLimit {
			end := TitleLimit - len("…")
			for end > 0 && !utf8.ValidString(title[:end]) {
				end--
			}
			title = strings.TrimSpace(title[:end]) + "…"
		}
		titles = append(titles, title)
	}
	if len(titles) < 2 {
		return nil
	}
	return titles
}

// RebaseBase holds the editor's starting snapshot for 3-way field rebasing.
type RebaseBase struct {
	Title              *string
	Description        *string
	AcceptanceCriteria *string
	ReviewRequired     *bool
}

// RebasePatch holds the mutable user-edited fields subject to 3-way merge.
type RebasePatch struct {
	Title              *string
	Description        *string
	AcceptanceCriteria *string
	ReviewRequired     *bool
	OverwriteConflicts bool
}

// RebaseFields reconciles a stale-version person edit against `prev` using `base`.
// Untouched fields are dropped so concurrent edits elsewhere are preserved;
// conflicting fields are reported in a *PolicyError unless OverwriteConflicts is true.
func RebaseFields(prev work.ItemV2, base RebaseBase, patch RebasePatch) (RebasePatch, error) {
	var conflicts []string
	rebaseTrimmed := func(field string, edit **string, orig *string, now string) {
		if *edit == nil {
			return
		}
		mine := strings.TrimSpace(**edit)
		if orig == nil {
			if mine != now && !patch.OverwriteConflicts {
				conflicts = append(conflicts, field)
			}
			return
		}
		was := strings.TrimSpace(*orig)
		switch {
		case mine == was:
			*edit = nil
		case now != was && now != mine && !patch.OverwriteConflicts:
			conflicts = append(conflicts, field)
		}
	}
	rebaseTrimmed(FieldTitle, &patch.Title, base.Title, prev.Title)
	rebaseTrimmed(FieldDescription, &patch.Description, base.Description, prev.Description)
	if patch.AcceptanceCriteria != nil {
		mine, now := *patch.AcceptanceCriteria, prev.AcceptanceCriteria
		switch {
		case base.AcceptanceCriteria == nil:
			if mine != now && !patch.OverwriteConflicts {
				conflicts = append(conflicts, FieldAcceptance)
			}
		case mine == *base.AcceptanceCriteria:
			patch.AcceptanceCriteria = nil
		case now != *base.AcceptanceCriteria && now != mine && !patch.OverwriteConflicts:
			conflicts = append(conflicts, FieldAcceptance)
		}
	}
	if patch.ReviewRequired != nil {
		mine, now := *patch.ReviewRequired, prev.ReviewRequired
		switch {
		case base.ReviewRequired == nil:
			if mine != now && !patch.OverwriteConflicts {
				conflicts = append(conflicts, FieldReviewRequired)
			}
		case mine == *base.ReviewRequired:
			patch.ReviewRequired = nil
		case now != *base.ReviewRequired && now != mine && !patch.OverwriteConflicts:
			conflicts = append(conflicts, FieldReviewRequired)
		}
	}
	if len(conflicts) > 0 {
		return patch, &PolicyError{
			Status: http.StatusConflict,
			Code:   "field_conflict",
			Message: "While you were editing, these fields changed elsewhere: " + strings.Join(conflicts, ", ") +
				". Send overwrite_conflicts to keep yours, or reread the item and edit again.",
			RawMessage: true,
			Fields:     conflicts,
		}
	}
	return patch, nil
}
