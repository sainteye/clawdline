package projectassistanthost

import (
	"context"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *Host) SessionMessageDirectory(ctx context.Context, project pa.ProjectScope, q pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	if _, _, err := h.background(ctx, pa.BotKey{MachineID: project.MachineID}, true); err != nil {
		return pa.BotDirectoryPage{}, err
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return pa.BotDirectoryPage{}, failure(pa.Disabled, "feature")
	}
	return st.SessionMessageDirectory(ctx, project, q)
}

func (h *Host) SendSessionMessage(ctx context.Context, project pa.ProjectScope, botID, key string, message app.SessionMessage) (pa.Receipt, error) {
	target := pa.BotKey{MachineID: project.MachineID, BotID: botID}
	feature, source, err := h.background(ctx, target, true)
	if err != nil {
		return pa.Receipt{}, err
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return pa.Receipt{}, failure(pa.Disabled, "feature")
	}
	bot, err := st.Bot(ctx, target)
	if err != nil {
		return pa.Receipt{}, err
	}
	if bot.Hidden || bot.Project.Kind != project.Kind || bot.Project.CanonicalID != project.CanonicalID {
		return pa.Receipt{}, failure(pa.NotFound, "recipient_bot")
	}
	r, err := h.runtime()
	if err != nil {
		return pa.Receipt{}, err
	}
	return r.SubmitSessionMessage(ctx, target, bot.Project, key, message, feature, source)
}
