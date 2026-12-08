package projectassistanthost

import (
	"context"
	"log"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// dreamCheck is how often the host looks for a Bot whose dream is due. A
// dream runs at most once a day per Bot; the check only finds the hour.
const dreamCheck = time.Hour

// dreamTick dreams each Bot in turn, one at a time, whenever its gates allow
// (app.DreamBot). It stops with the host's background work.
func (h *Host) dreamTick(ctx context.Context) {
	ticker := time.NewTicker(dreamCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.dreamAll(ctx)
		}
	}
}

func (h *Host) dreamAll(ctx context.Context) {
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return
	}
	loc, err := time.LoadLocation(h.o.Lead.TimeZone)
	if err != nil || h.o.Lead.TimeZone == "" {
		loc = time.Local
	}
	query := pa.ListBots{MachineID: h.o.MachineID, PageSize: pa.MaxPageRows}
	for {
		page, err := st.List(ctx, query)
		if err != nil {
			return
		}
		for _, b := range page.Items {
			if ctx.Err() != nil {
				return
			}
			out, run, err := app.DreamBot(ctx, app.CombineDreamStore(st, featurestore.NewDreamStore(st)), h.o.Lead.Dream, b.Bot.Key, app.DreamOptions{Now: h.o.Clock(), Location: loc, ID: h.o.ID(), QuotaNear: h.o.Lead.QuotaNear})
			switch {
			case err != nil:
				// Only the code: a model's answer can quote the person.
				code := string(pa.Code(err))
				if code == "" {
					code = "model_or_store"
				}
				log.Printf("bots: dream for %s failed: %s", b.Bot.Key.BotID, code)
			case run != nil:
				log.Printf("bots: dream for %s applied %d added, %d changed, %d notes", b.Bot.Key.BotID, len(run.Added), len(run.Changed), len(run.Notes))
			case out == app.DreamStale:
				log.Printf("bots: dream for %s waits: memory changed while it ran", b.Bot.Key.BotID)
			}
		}
		if page.NextCursor == "" {
			return
		}
		query.Cursor = page.NextCursor
	}
}
