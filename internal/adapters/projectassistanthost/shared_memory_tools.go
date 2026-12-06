package projectassistanthost

import (
	"context"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *toolScope) bindSharedMemoryTool(tools *NativeWork) {
	if s.h.o.ManageSharedMemory == nil || !s.q.Bot.Lead || s.q.Bot.Hidden || s.taskOwner.BotID != "" {
		return
	}
	tools.manageSharedMemory = func(ctx context.Context, q app.SharedMemoryRequest) (app.SharedMemoryView, error) {
		ctx, done, err := s.bound(ctx)
		if err != nil {
			return app.SharedMemoryView{}, err
		}
		defer done()
		bot, err := s.h.store.Bot(ctx, s.q.Bot.Key)
		if err != nil {
			return app.SharedMemoryView{}, err
		}
		if !bot.Lead || bot.Hidden {
			return app.SharedMemoryView{}, failure(pa.ScopeDenied, "lead_role")
		}
		if q.Action != "read" {
			if !pa.DirectUserTurn(s.turn) {
				return app.SharedMemoryView{}, failure(pa.ScopeDenied, "lead_user_turn")
			}
			if err := s.journal(ctx, "manageSharedMemory"); err != nil {
				return app.SharedMemoryView{}, err
			}
		}
		return s.h.o.ManageSharedMemory(ctx, q)
	}
}

func (w NativeWork) SharedMemoryAvailable() bool { return w.manageSharedMemory != nil }

func (w NativeWork) ManageSharedMemory(ctx context.Context, q app.SharedMemoryRequest) (app.SharedMemoryView, error) {
	if !w.SharedMemoryAvailable() {
		return app.SharedMemoryView{}, failure(pa.ScopeDenied, "lead_role")
	}
	return w.manageSharedMemory(ctx, q)
}
