package workv2

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/work"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func assertPolicyError(t *testing.T, err error, wantStatus int, wantCode string) *PolicyError {
	t.Helper()
	var pe *PolicyError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *PolicyError(%d %s), got %v", wantStatus, wantCode, err)
	}
	if pe.Status != wantStatus || pe.Code != wantCode {
		t.Fatalf("got PolicyError(%d %s), want (%d %s)", pe.Status, pe.Code, wantStatus, wantCode)
	}
	return pe
}

func TestValidateTextAndAcceptance(t *testing.T) {
	if err := ValidateText(strings.Repeat("a", TitleLimit), strings.Repeat("b", DescriptionLimit)); err != nil {
		t.Fatalf("exact bounds should pass, got %v", err)
	}
	assertPolicyError(t, ValidateText(strings.Repeat("a", TitleLimit+1), ""), http.StatusBadRequest, "invalid_title")
	assertPolicyError(t, ValidateText("ok", strings.Repeat("a", DescriptionLimit+1)), http.StatusRequestEntityTooLarge, "description_too_large")

	if err := ValidateAcceptance(strings.Repeat("c", DescriptionLimit)); err != nil {
		t.Fatalf("exact 64 KiB acceptance should pass, got %v", err)
	}
	assertPolicyError(t, ValidateAcceptance(strings.Repeat("c", DescriptionLimit+1)), http.StatusRequestEntityTooLarge, "acceptance_too_large")
	assertPolicyError(t, ValidateAcceptance(string([]byte{0xff, 0xfe})), http.StatusBadRequest, "invalid_acceptance")

	if !AllowedReferenceMediaType(MediaTypePNG) || !AllowedReferenceMediaType(MediaTypeJPEG) || AllowedReferenceMediaType("image/gif") {
		t.Fatal("unexpected media type check result")
	}
}

func TestFormatPlanReviewDocument(t *testing.T) {
	title, body := FormatPlanReviewDocument(nil)
	if title != PlanReviewTitle || body != "" {
		t.Fatalf("empty review: got (%q, %q)", title, body)
	}
	title, body = FormatPlanReviewDocument(json.RawMessage(`{"verdict":"approved","notes":"looks good"}`))
	if title != "Plan review: approved" || !strings.Contains(body, `"notes": "looks good"`) {
		t.Fatalf("approved review: got (%q, %q)", title, body)
	}
	// Oversized multi-byte review must truncate on a valid UTF-8 boundary.
	huge := json.RawMessage(`{"verdict":"needs_work","text":"` + strings.Repeat("中", DescriptionLimit/2) + `"}`)
	title, body = FormatPlanReviewDocument(huge)
	if title != "Plan review: needs_work" || len(body) > DescriptionLimit || !utf8.ValidString(body) {
		t.Fatalf("truncated review invalid: title=%q len=%d valid=%v", title, len(body), utf8.ValidString(body))
	}
	if !strings.HasSuffix(body, "[Review receipt truncated; see the referenced task for the full review.]") {
		t.Fatalf("missing truncation notice: tail=%q", body[len(body)-80:])
	}
}

func TestDescriptionStepTitles(t *testing.T) {
	if got := DescriptionStepTitles("- single item only"); got != nil {
		t.Fatalf("single item should return nil, got %v", got)
	}
	got := DescriptionStepTitles("Intro\n- First step\n  - nested ignored\n2) Second step\n+ Third step\n")
	if len(got) != 3 || got[0] != "First step" || got[1] != "Second step" || got[2] != "Third step" {
		t.Fatalf("unexpected step titles: %v", got)
	}
}

func TestRebaseFields(t *testing.T) {
	prev := work.ItemV2{
		Title:              "Server Title",
		Description:        "Original Desc",
		AcceptanceCriteria: "Original AC",
		ReviewRequired:     true,
	}
	// Editing only description while title changed remotely succeeds and drops untouched title.
	merged, err := RebaseFields(prev, RebaseBase{
		Title:          strPtr("Old Title"),
		Description:    strPtr("Original Desc"),
		ReviewRequired: boolPtr(false),
	}, RebasePatch{
		Title:          strPtr("Old Title"),
		Description:    strPtr("My New Desc"),
		ReviewRequired: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("unexpected conflict: %v", err)
	}
	if merged.Title != nil || merged.ReviewRequired != nil || merged.Description == nil || *merged.Description != "My New Desc" {
		t.Fatalf("unexpected merged patch: %+v", merged)
	}

	// Editing a field that also changed remotely reports field_conflict with RawMessage=true unless OverwriteConflicts is set.
	_, err = RebaseFields(prev, RebaseBase{Title: strPtr("Old Title")}, RebasePatch{Title: strPtr("Client Title")})
	pe := assertPolicyError(t, err, http.StatusConflict, "field_conflict")
	if !pe.RawMessage || len(pe.Fields) != 1 || pe.Fields[0] != FieldTitle {
		t.Fatalf("expected RawMessage=true and Fields=[title], got %+v", pe)
	}
	forced, err := RebaseFields(prev, RebaseBase{Title: strPtr("Old Title")}, RebasePatch{Title: strPtr("Client Title"), OverwriteConflicts: true})
	if err != nil || forced.Title == nil || *forced.Title != "Client Title" {
		t.Fatalf("expected forced overwrite to succeed, got %+v err=%v", forced, err)
	}
}
