package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
)

func TestHumanDocumentLocatorUsesRouteSessionAndMachine(t *testing.T) {
	const machine = "mac_example"
	const route = "pane-17"
	good := "https://app.clawdline.com/#document=1&machine=" + machine + "&session=" + route + "&scope=project&path=brief.md"
	if err := ValidateHumanDocumentURL(good, machine, route); err != nil {
		t.Fatalf("valid locator: %v", err)
	}
	for _, raw := range []string{
		"https://app.clawdline.com/#document=1&machine=mac_other&session=pane-17&scope=project&path=brief.md",
		"https://app.clawdline.com/#document=1&machine=mac_example&session=conversation-17&scope=project&path=brief.md",
		good + "&path=other.md",
		"https://app.clawdline.com/#document=1%26machine=mac_example&session=pane-17&scope=project&path=brief.md",
		"https://app.clawdline.com/#document=1&machine=mac_example&session=pane-17&scope=project&path=../secret.md",
		"https://other.example/#document=1&machine=mac_example&session=pane-17&scope=project&path=brief.md",
	} {
		if ValidateHumanDocumentURL(raw, machine, route) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestHumanDocumentLocatorAcceptsHTMLWithoutRelaxingItsTarget(t *testing.T) {
	const machine, route = "mac_example", "pane-17"
	base := "https://app.clawdline.com/#document=1&machine=mac_example&session=pane-17&scope=project&path=report.html"
	for _, raw := range []string{base, strings.Replace(base, "report.html", "report.HTML", 1),
		strings.Replace(base, "scope=project", "scope=task&task=11111111-1111-4111-8111-111111111111", 1)} {
		if err := ValidateHumanDocumentURL(raw, machine, route); err != nil {
			t.Errorf("HTML locator rejected: %v", err)
		}
	}
	for _, raw := range []string{
		strings.Replace(base, "mac_example", "mac_other", 1),
		strings.Replace(base, "pane-17", "pane-18", 1),
		strings.Replace(base, "report.html", "../report.html", 1),
		base + "&path=other.html",
		strings.Replace(base, "report.html", "report.xhtml", 1),
		strings.Replace(base, "report.html", "report.js", 1),
	} {
		if ValidateHumanDocumentURL(raw, machine, route) == nil {
			t.Errorf("unsafe or unsupported HTML locator accepted: %q", raw)
		}
	}
}

func TestHumanInterventionsPruneOnlyResolvedHistoryAndPreserveCount(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	service := NewHumanInterventions(&st.Work.Items, &st.Work.Workflow)
	now := time.Unix(1700000000, 0)
	service.Now = func() time.Time { now = now.Add(time.Second); return now }
	c := CreateHumanIntervention{SourceConversation: "root", SourceLabel: "Manager", TargetConversation: "target", TargetSession: "pane-17",
		Kind: "read", Title: "Read report", Summary: "A release needs review.", Action: "Read the report.", Reason: "Only the person can review it."}
	ctx := context.Background()
	for i := 0; i < store.HumanInterventionsTotalLimit; i++ {
		c.TargetConversation = fmt.Sprintf("target-%d", i)
		row, _, err := service.Create(ctx, c, store.ReceiptKey{}, nil)
		if err != nil {
			t.Fatal(i, err)
		}
		if i == 0 {
			if _, _, err := service.Update(ctx, row.ID, c.TargetConversation, "resolve", "", 1, store.ReceiptKey{}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	c.TargetConversation = "fresh"
	if _, _, err := service.Create(ctx, c, store.ReceiptKey{}, nil); err != nil {
		t.Fatalf("prune resolved: %v", err)
	}
	_, pruned, err := service.List(ctx, "fresh")
	if err != nil || pruned != 1 {
		t.Fatalf("retention: %d %v", pruned, err)
	}
	if _, _, err := service.Create(ctx, c, store.ReceiptKey{}, nil); err == nil {
		t.Fatal("full of open rows accepted another")
	} else {
		var typed *WorkError
		if !errors.As(err, &typed) || typed.Status != http.StatusInsufficientStorage || typed.Code != "interventions_full" {
			t.Fatalf("full: %v", err)
		}
	}
}

func TestHumanInterventionReadAndResolutionSurviveStoreReopen(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHumanInterventions(&st.Work.Items, &st.Work.Workflow)
	c := CreateHumanIntervention{SourceConversation: "source", SourceLabel: "Manager", TargetConversation: "target", TargetSession: "pane-17",
		Kind: "answer", Title: "Choose a date", Summary: "A date is needed.", Action: "Choose the date.", Reason: "Only the person knows it."}
	row, _, err := h.Create(context.Background(), c, store.ReceiptKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	read, _, err := h.Update(context.Background(), row.ID, "target", "read", "", row.Version, store.ReceiptKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h = NewHumanInterventions(&st.Work.Items, &st.Work.Workflow)
	rows, _, err := h.List(context.Background(), "target")
	if err != nil || len(rows) != 1 || rows[0].ReadAt == nil || rows[0].ResolvedAt != nil || rows[0].Version != read.Version {
		t.Fatalf("reopened read: %+v, %v", rows, err)
	}
	resolved, _, err := h.Update(context.Background(), row.ID, "target", "resolve", "", read.Version, store.ReceiptKey{}, nil)
	if err != nil || resolved.ResolvedAt == nil {
		t.Fatalf("resolve: %+v, %v", resolved, err)
	}
}

func TestBrowserTakeoverNoteSurvivesReading(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	service := NewHumanInterventions(&st.Work.Items, &st.Work.Workflow)
	c := CreateHumanIntervention{SourceConversation: "root", TargetConversation: "target", TargetSession: "pane-17", Kind: "browser", Title: "Sign in", Summary: "The page needs sign-in.", Action: "Take over the tab.", Reason: "The person signs in."}
	note, _, err := service.Create(context.Background(), c, store.ReceiptKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := service.List(context.Background(), "target")
	if err != nil || len(rows) != 1 || rows[0].Kind != "browser" || rows[0].ID != note.ID {
		t.Fatalf("browser note lost: %+v %v", rows, err)
	}
}

// Another device marking a Note read must not make a copy loaded before the
// read conflict; resolving and reopening still race on the version.
func TestHumanInterventionReadDoesNotBlockResolveFromOlderCopy(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := NewHumanInterventions(&st.Work.Items, &st.Work.Workflow)
	c := CreateHumanIntervention{SourceConversation: "source", TargetConversation: "target", TargetSession: "pane-17",
		Kind: "answer", Title: "Choose a date", Summary: "A date is needed.", Action: "Choose the date.", Reason: "Only the person knows it."}
	row, _, err := h.Create(context.Background(), c, store.ReceiptKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	read, _, err := h.Update(context.Background(), row.ID, "target", "read", "", row.Version, store.ReceiptKey{}, nil)
	if err != nil || read.ReadAt == nil {
		t.Fatalf("read: %+v %v", read, err)
	}
	if _, _, err = h.Update(context.Background(), row.ID, "target", "read", "", row.Version, store.ReceiptKey{}, nil); err != nil {
		t.Fatalf("second read from an older copy: %v", err)
	}
	resolved, _, err := h.Update(context.Background(), row.ID, "target", "resolve", "done", row.Version, store.ReceiptKey{}, nil)
	if err != nil || resolved.ResolvedAt == nil {
		t.Fatalf("resolve from the copy loaded before the read: %+v %v", resolved, err)
	}
	var typed *WorkError
	if _, _, err = h.Update(context.Background(), row.ID, "target", "reopen", "", row.Version, store.ReceiptKey{}, nil); !errors.As(err, &typed) || typed.Code != "version_conflict" {
		t.Fatalf("reopen against a resolution it did not see: %v", err)
	}
}
