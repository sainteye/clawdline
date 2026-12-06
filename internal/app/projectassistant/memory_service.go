package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *Service) Forget(ctx context.Context, request ForgetRequest) (pa.MemoryRevision, error) {
	a, err := s.authorize(ctx, request.Command.Key, true)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	bot, err := s.opts.Repository.Bot(ctx, request.Command.Key)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if request.Project != bot.Project {
		return pa.MemoryRevision{}, serviceFailure(pa.ScopeDenied, "memory_project")
	}
	request.Command, err = canonicalCommand(request.Command, pa.ForgetOperation, a.PrincipalID, struct {
		Project          pa.ProjectScope
		ExpectedRevision int64
		SourceIDs        []string
	}{request.Project, request.ExpectedRevision, request.SourceIDs})
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if _, err = s.authorizeEffect(ctx, request.Command.Key, true, a); err != nil {
		return pa.MemoryRevision{}, err
	}
	return s.opts.Memory.Forget(ctx, request)
}

// UndoDream reverses one kept dream run for the person, with the same write
// authority as forgetting.
func (s *Service) UndoDream(ctx context.Context, command pa.Command, id string) (pa.MemoryRevision, error) {
	a, err := s.authorize(ctx, command.Key, true)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	st, ok := s.opts.Repository.(DreamStore)
	if !ok || id == "" {
		return pa.MemoryRevision{}, serviceFailure(pa.Unsupported, "dream_undo")
	}
	command, err = canonicalCommand(command, pa.MemorySaveOperation, a.PrincipalID, struct{ Undo string }{id})
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if _, err = s.authorizeEffect(ctx, command.Key, true, a); err != nil {
		return pa.MemoryRevision{}, err
	}
	return UndoDream(ctx, st, command, id)
}

func (s *Service) SaveMemory(ctx context.Context, request MemoryWrite) (pa.MemoryRevision, error) {
	return s.saveMemory(ctx, request, pa.PersonMemorySource(request.Entry.ID))
}

// SaveApprovedBotMemory saves a Bot's wording after the person approves it.
func (s *Service) SaveApprovedBotMemory(ctx context.Context, request MemoryWrite) (pa.MemoryRevision, error) {
	return s.saveMemory(ctx, request, pa.ApprovedBotMemorySource)
}

func (s *Service) saveMemory(ctx context.Context, request MemoryWrite, author string) (pa.MemoryRevision, error) {
	a, err := s.authorize(ctx, request.Command.Key, true)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	bot, err := s.opts.Repository.Bot(ctx, request.Command.Key)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if request.Entry.Key != bot.Key || request.Entry.Project != bot.Project || request.Entry.ID == "" {
		return pa.MemoryRevision{}, serviceFailure(pa.ScopeDenied, "memory_entry")
	}
	if err = pa.ValidateMessage(request.Entry.Text); err != nil {
		return pa.MemoryRevision{}, err
	}
	// Only the service entry point determines the source. Ignore client provenance.
	request.Entry.Sources = []pa.MemorySource{{ID: "manual:" + request.Entry.ID, Key: bot.Key, Project: bot.Project, Kind: author, Revision: request.ExpectedRevision}}
	request.Entry.Revision = request.ExpectedRevision
	request.Entry.Forgotten = false
	request.Command, err = canonicalCommand(request.Command, pa.MemorySaveOperation, a.PrincipalID, struct {
		Entry            pa.MemoryEntry
		ExpectedRevision int64
	}{request.Entry, request.ExpectedRevision})
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if _, err = s.authorizeEffect(ctx, request.Command.Key, true, a); err != nil {
		return pa.MemoryRevision{}, err
	}
	return s.opts.Memory.Save(ctx, request)
}
