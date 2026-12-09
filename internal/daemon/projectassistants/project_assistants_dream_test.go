package projectassistants

import (
	"strings"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A kept dream shows in the memory view with its entries authored by
// dreaming, and the person, not a read-only grant, undoes it once.
func TestDreamHistoryAndUndoOverHTTP(t *testing.T) {
	f, _ := memorySettingsFixture(t)
	g := f.get(t, f.local)
	db := store.New(f.s.Store.ProjectAssistantDatabase())
	current, err := db.Current(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := db.Bot(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	entry := pa.MemoryEntry{ID: "dream-x-1", Key: f.key, Project: bot.Project, Text: "Dreamed fact", Revision: current.Revision,
		Sources: []pa.MemorySource{{ID: "dream:x", Key: f.key, Project: bot.Project, Kind: pa.DreamSource, Revision: current.Revision}}}
	run := pa.DreamRun{ID: "x", At: time.Now(), Revision: current.Revision + 1, Added: []string{"Dreamed fact"}, Changed: []string{}, Notes: []string{}, Created: []string{entry.ID}, Before: []pa.MemoryEntry{}}
	if _, err = store.NewDreamStore(db).ApplyDream(t.Context(), app.DreamWrite{Command: pa.Command{Key: f.key, Operation: pa.MemorySaveOperation, IdempotencyKey: "dream-x", ContentHash: strings.Repeat("a", 64)},
		Project: bot.Project, ExpectedRevision: current.Revision, Upserts: []pa.MemoryEntry{entry}, Run: &run}); err != nil {
		t.Fatal(err)
	}
	read := f.request(t, "GET", memoryViewURL(f, g.Conversation.ID, nil), f.readonly, nil)
	paAssertHTTPContract(t, read, 200, "ProjectAssistantMemoryViewResponse")
	v := paHTTPDecode[contract.ProjectAssistantMemoryViewResponse](t, read)
	if v.View.Dreams == nil || len(v.View.Dreams.Runs) != 1 || v.View.Dreams.Runs[0].ID != "x" || v.View.Dreams.Runs[0].Undone {
		t.Fatalf("dreams %+v", v.View.Dreams)
	}
	authored := false
	for _, layer := range v.View.Layers {
		for _, row := range layer.Entries {
			authored = authored || row.ID == entry.ID && row.Author == pa.DreamSource
		}
	}
	if !authored {
		t.Fatal("a dream's entry names dreaming as its author", v.View.Layers)
	}
	undo := contract.ProjectAssistantDreamUndoRequest{Command: f.command(pa.MemorySaveOperation, "undo-x"), DreamID: "x"}
	path := "/v1/project-assistants/" + f.key.BotID + "/memory/dream-undo"
	if w := f.request(t, "POST", path, f.readonly, undo); w.Code < 400 {
		t.Fatal("a read-only grant undid a dream", w.Code)
	}
	paServerOK(t, f.request(t, "POST", path, f.local, undo))
	again := contract.ProjectAssistantDreamUndoRequest{Command: f.command(pa.MemorySaveOperation, "undo-x-again"), DreamID: "x"}
	if w := f.request(t, "POST", path, f.local, again); w.Code != 409 {
		t.Fatal("a run is undone once", w.Code, w.Body.String())
	}
	v = paHTTPDecode[contract.ProjectAssistantMemoryViewResponse](t, f.request(t, "GET", memoryViewURL(f, g.Conversation.ID, nil), f.readonly, nil))
	if !v.View.Dreams.Runs[0].Undone {
		t.Fatal("undone run", v.View.Dreams)
	}
	for _, layer := range v.View.Layers {
		for _, row := range layer.Entries {
			if row.ID == entry.ID {
				t.Fatal("undo left the dreamed entry")
			}
		}
	}
}
