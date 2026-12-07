package projectassistants

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The Library shows picture thumbnails and the Bot's space, and the person
// deletes the files older than 30 days after seeing the count. The bytes leave
// the disk and the chat keeps each card, marked deleted.
func TestProjectAssistantLibraryPruneBrowser(t *testing.T) {
	dir := os.Getenv("CLAWDLINE_LIBRARY_E2E_DIR")
	if dir == "" {
		t.Skip("set CLAWDLINE_LIBRARY_E2E_DIR for headless library acceptance")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := libraryUIFixture(t)
	root := filepath.Join(f.s.cfg.Dir, "project-assistants", "attachments")
	ctx := context.Background()
	db := store.New(f.s.store.ProjectAssistantDatabase())
	x, err := db.Export(ctx, f.key)
	if err != nil {
		t.Fatal(err)
	}
	fence := pa.Fence{Key: f.key, Project: x.Bot.Project, ConversationID: x.Conversation.ID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
	picture := func(c color.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 160, 120))
		for y := 0; y < 120; y++ {
			for x := 0; x < 160; x++ {
				img.Set(x, y, color.RGBA{c.R, c.G, uint8(int(c.B) + x/2), 255})
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	old, err := (store.Attachments{Dir: root}).Put(f.key, "image/png", picture(color.RGBA{200, 90, 40, 255}))
	if err != nil {
		t.Fatal(err)
	}
	recent, err := (store.Attachments{Dir: root}).Put(f.key, "image/png", picture(color.RGBA{40, 140, 90, 255}))
	if err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(f.project, "chart.png")
	if err = os.WriteFile(shot, picture(color.RGBA{60, 80, 200, 255}), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := (store.Outputs{Dir: root}).Snapshot(ctx, f.key, f.project, shot, false, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	out.ID, out.Name = "old-chart", "chart.png"
	data := []byte("An old upload.\n")
	file := inputFixtureFile("22222222-2222-4222-8222-222222222222", "old-notes.txt", data)
	input := pa.InputFile{ID: file.ID, Name: file.Name, Bytes: file.Bytes, SHA256: file.Sha256}
	if _, err = (store.Inputs{Dir: root}).Put(ctx, fence, input, 0, data, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-40 * 24 * time.Hour)
	messages := []pa.Message{
		{ID: "old-picture", Fence: fence, Kind: pa.UserMessage, Attachments: []pa.Attachment{old}, Files: []pa.InputFile{input}, At: long},
		{ID: "old-chart", Fence: fence, Kind: pa.AssistantMessage, Text: "chart", Output: &out, At: long.Add(time.Minute)},
		{ID: "recent-picture", Fence: fence, Kind: pa.UserMessage, Attachments: []pa.Attachment{recent}, At: time.Now().Add(-2 * time.Hour)},
	}
	if _, err = db.Commit(ctx, app.Mutation{Command: libraryFixtureCommand(f.key, "prune-seed"), ExpectedVersion: x.Bot.Version, Messages: messages, Receipt: pa.Receipt{ID: "prune-seeded", State: pa.EffectDelivered}}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := (store.Outputs{Dir: root}).Path(f.key, out)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.h)
	defer server.Close()
	cmd := exec.Command("node", "../../../web/console/tools/project-assistants-library-prune.e2e.mjs")
	cmd.Env = append(os.Environ(), "BOTS_ORIGIN="+server.URL, "BOTS_TOKEN="+f.local, "BOTS_MACHINE="+f.key.MachineID, "BOTS_BOT="+f.key.BotID, "BOTS_ARTIFACTS="+dir)
	log, err := cmd.CombinedOutput()
	_ = os.WriteFile(filepath.Join(dir, "library-prune-browser.log"), log, 0600)
	if err != nil {
		t.Fatalf("headless library prune: %v\n%s", err, log)
	}
	bot := (store.Attachments{Dir: root})
	if _, err := bot.Read(f.key, old); err == nil {
		t.Fatal("the old picture's bytes are still on disk")
	}
	if _, err := bot.Read(f.key, recent); err != nil {
		t.Fatalf("the recent picture was removed: %v", err)
	}
	if _, err := os.Stat(snapshot); !os.IsNotExist(err) {
		t.Fatalf("the old output snapshot remains: %v", err)
	}
	if _, _, err := (store.Inputs{Dir: root}).Resolve(ctx, fence, input.ID); err == nil {
		t.Fatal("the old upload is still readable")
	}
	t.Log("real HTTP, SQLite and disk; zero provider/model requests")
	if f.providerCalls.Load() != 0 {
		t.Fatal("library prune invoked a provider")
	}
}
