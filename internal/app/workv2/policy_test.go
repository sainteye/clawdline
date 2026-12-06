package workv2

import (
	"context"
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

func TestValidateTextAndAcceptance(t *testing.T) {
	if err := ValidateText("ok", "body"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ValidateText(strings.Repeat("a", TitleLimit+1), ""); err == nil {
		t.Fatal("expected title limit error")
	}
	if err := ValidateText("ok", strings.Repeat("a", DescriptionLimit+1)); err == nil {
		t.Fatal("expected description limit error")
	}
	if err := ValidateAcceptance(string([]byte{0xff, 0xfe})); err == nil {
		t.Fatal("expected invalid UTF-8 acceptance error")
	}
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

	// Editing a field that also changed remotely reports field_conflict unless OverwriteConflicts is set.
	_, err = RebaseFields(prev, RebaseBase{Title: strPtr("Old Title")}, RebasePatch{Title: strPtr("Client Title")})
	var pe *PolicyError
	if !errors.As(err, &pe) || pe.Status != http.StatusConflict || pe.Code != "field_conflict" || len(pe.Fields) != 1 || pe.Fields[0] != FieldTitle {
		t.Fatalf("expected field_conflict on title, got %v", err)
	}
	forced, err := RebaseFields(prev, RebaseBase{Title: strPtr("Old Title")}, RebasePatch{Title: strPtr("Client Title"), OverwriteConflicts: true})
	if err != nil || forced.Title == nil || *forced.Title != "Client Title" {
		t.Fatalf("expected forced overwrite to succeed, got %+v err=%v", forced, err)
	}
}

type fakeItemReader struct {
	item work.ItemV2
}

func (f fakeItemReader) WorkV2Item(context.Context, string) (work.ItemV2, error) { return f.item, nil }
func (f fakeItemReader) WorkV2Items(context.Context, string, string, string, string, int) ([]work.ItemV2, bool, error) {
	return []work.ItemV2{f.item}, false, nil
}
func (f fakeItemReader) WorkV2Assignments(context.Context, string) ([]work.AssignmentV2, error) {
	return nil, nil
}
func (f fakeItemReader) WorkV2Documents(context.Context, string) ([]work.DocumentV2, error) {
	return nil, nil
}
func (f fakeItemReader) WorkV2Images(context.Context, string) ([]work.ImageV2, error) {
	return nil, nil
}
func (f fakeItemReader) WorkV2Steps(context.Context, string) ([]work.StepV2, error) { return nil, nil }
func (f fakeItemReader) WorkV2Events(context.Context, string, int64, int) ([]work.EventV2, error) {
	return nil, nil
}
func (f fakeItemReader) WorkV2Proposals(context.Context, string, int) ([]work.ProposalV2, bool, error) {
	return nil, false, nil
}
func (f fakeItemReader) WorkV2AwaitedAssignments(context.Context) ([]work.AssignmentV2, error) {
	return nil, nil
}

func TestItemReaderInterfaceIsPureAndMockable(t *testing.T) {
	var reader ItemReader = fakeItemReader{item: work.ItemV2{ID: "item-1", Title: "Demo"}}
	got, err := reader.WorkV2Item(context.Background(), "item-1")
	if err != nil || got.Title != "Demo" {
		t.Fatalf("unexpected reader result: %+v err=%v", got, err)
	}
}
