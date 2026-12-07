package projectassistants

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Deleting files older than 30 days marks their cards deleted, removes their
// bytes, keeps a picture a newer message still shows, and replays exactly.
func TestProjectAssistantLibraryPruneHTTP(t *testing.T) {
	f := libraryUIFixture(t)
	ctx := context.Background()
	root := filepath.Join(f.s.cfg.Dir, "project-assistants", "attachments")
	db := store.New(f.s.store.ProjectAssistantDatabase())
	x, err := db.Export(ctx, f.key)
	if err != nil {
		t.Fatal(err)
	}
	fence := pa.Fence{Key: f.key, Project: x.Bot.Project, ConversationID: x.Conversation.ID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
	var b bytes.Buffer
	if err = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	shared, err := (store.Attachments{Dir: root}).Put(f.key, "image/png", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	b.Reset()
	if err = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 5, 3))); err != nil {
		t.Fatal(err)
	}
	alone, err := (store.Attachments{Dir: root}).Put(f.key, "image/png", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.project, "old.txt")
	if err = os.WriteFile(path, []byte("an old result\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := (store.Outputs{Dir: root}).Snapshot(ctx, f.key, f.project, path, false, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	out.ID, out.Name = "old-result", "old.txt"
	snapshot, _ := (store.Outputs{Dir: root}).Path(f.key, out)
	long := time.Now().Add(-40 * 24 * time.Hour)
	messages := []pa.Message{
		{ID: "old-pictures", Fence: fence, Kind: pa.UserMessage, Attachments: []pa.Attachment{shared, alone}, At: long},
		{ID: "old-result", Fence: fence, Kind: pa.AssistantMessage, Text: "result", Output: &out, At: long.Add(time.Minute)},
		{ID: "new-picture", Fence: fence, Kind: pa.UserMessage, Attachments: []pa.Attachment{shared}, At: time.Now()},
	}
	if _, err = db.Commit(ctx, app.Mutation{Command: libraryFixtureCommand(f.key, "prune-http-seed"), ExpectedVersion: x.Bot.Version, Messages: messages, Receipt: pa.Receipt{ID: "prune-http-seed", State: pa.EffectDelivered}}); err != nil {
		t.Fatal(err)
	}
	usagePath := "/v1/project-assistants/" + f.key.BotID + "/library/usage?machine_id=" + f.key.MachineID
	prunePath := "/v1/project-assistants/" + f.key.BotID + "/library/prune"
	rec := f.request(t, "GET", usagePath, f.readonly, nil)
	paServerOK(t, rec)
	before := paHTTPDecode[contract.ProjectAssistantLibraryUsage](t, rec)
	if before.Files < 6 || before.Bytes <= 0 {
		t.Fatalf("usage %+v", before)
	}
	q := contract.ProjectAssistantLibraryPruneRequest{Command: f.command(pa.LibraryPruneOperation, "prune-preview"), OlderThanDays: 30, DryRun: true}
	if rec = f.request(t, "POST", prunePath, f.readonly, q); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only prune: %d %s", rec.Code, rec.Body)
	}
	rec = f.request(t, "POST", prunePath, f.local, q)
	paServerOK(t, rec)
	preview := paHTTPDecode[contract.ProjectAssistantLibraryPruneResult](t, rec)
	want := alone.Bytes + out.Bytes
	if preview.Files != 3 || preview.Bytes != want || preview.Failed != 0 || preview.Usage != before {
		t.Fatalf("preview %+v, want 3 files and %d bytes", preview, want)
	}
	if _, err = os.Stat(snapshot); err != nil {
		t.Fatal("a preview removed bytes")
	}
	q.DryRun, q.Command = false, f.command(pa.LibraryPruneOperation, "prune-run")
	rec = f.request(t, "POST", prunePath, f.local, q)
	paServerOK(t, rec)
	done := paHTTPDecode[contract.ProjectAssistantLibraryPruneResult](t, rec)
	if done.Files != 3 || done.Bytes != want || done.Failed != 0 || done.Usage.Bytes != before.Bytes-want {
		t.Fatalf("prune %+v", done)
	}
	if _, err = os.Stat(snapshot); !os.IsNotExist(err) {
		t.Fatal("output snapshot remains")
	}
	if _, err = (store.Attachments{Dir: root}).Read(f.key, alone); err == nil {
		t.Fatal("old picture remains")
	}
	if _, err = (store.Attachments{Dir: root}).Read(f.key, shared); err != nil {
		t.Fatalf("a picture a newer message shows was removed: %v", err)
	}
	rec = f.request(t, "POST", prunePath, f.local, q)
	paServerOK(t, rec)
	if replay := paHTTPDecode[contract.ProjectAssistantLibraryPruneResult](t, rec); replay.Files != 3 || replay.Bytes != 0 {
		t.Fatalf("replay %+v", replay)
	}
	after, err := db.Export(ctx, f.key)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range after.Messages {
		switch m.ID {
		case "old-pictures":
			if !m.Attachments[0].Deleted || !m.Attachments[1].Deleted {
				t.Fatal("old pictures not marked")
			}
		case "old-result":
			if !m.Output.Deleted {
				t.Fatal("old output not marked")
			}
		case "new-picture", "library-input":
			for _, a := range m.Attachments {
				if a.Deleted {
					t.Fatal("a recent picture was marked")
				}
			}
		}
	}
	paAssertHTTPFailure(t, f.request(t, "GET", paOutputFixturePath(f, messages[1], 0, false), f.local, nil), http.StatusNotFound, pa.NotFound)
	got := f.get(t, f.local)
	view := paHTTPDecode[contract.ProjectAssistantReadViewResponse](t, f.request(t, "GET", paViewURL(f.key, got.Conversation.ID, pa.ReadViewSnapshot, "", "", 0, 100), f.local, nil))
	events := paHTTPDecode[contract.ProjectAssistantReadViewResponse](t, f.request(t, "GET", paViewURL(f.key, got.Conversation.ID, pa.ReadViewEvents, view.SourceEpoch, "", 0, 100), f.local, nil))
	announced := 0
	for _, row := range events.Items {
		if row.Event != nil && row.Event.Kind == "files_deleted" && row.Event.Message != nil {
			announced++
		}
	}
	if announced != 2 {
		t.Fatalf("files_deleted events=%d, want one per changed message", announced)
	}
	seen := 0
	for _, row := range view.Items {
		if row.Message != nil && row.Message.ID == "new-picture" && row.Message.Attachments[0].Deleted {
			t.Fatal("read view marks the recent picture")
		}
	}
	page := paHTTPDecode[contract.ProjectAssistantReadViewResponse](t, f.request(t, "GET", paViewURL(f.key, got.Conversation.ID, pa.ReadViewHistory, view.SourceEpoch, view.NextCursor, 0, 100), f.local, nil))
	for _, row := range append(view.Items, page.Items...) {
		if row.Message != nil && row.Message.ID == "old-result" && row.Message.Output.Deleted {
			seen++
		}
	}
	if seen != 1 {
		t.Fatal("the read view does not show the deleted output")
	}
	for _, days := range []int64{0, pa.MaxLibraryPruneDays + 1} {
		bad := contract.ProjectAssistantLibraryPruneRequest{Command: f.command(pa.LibraryPruneOperation, "prune-bad"), OlderThanDays: days}
		paAssertHTTPFailure(t, f.request(t, "POST", prunePath, f.local, bad), http.StatusBadRequest, pa.Invalid)
	}
	if f.providerCalls.Load() != 0 {
		t.Fatal("library prune invoked a provider")
	}
}
