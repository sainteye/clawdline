package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *Service) Edit(ctx context.Context, c pa.Command, settings pa.EditBot) (pa.Bot, pa.Receipt, error) {
	a, err := s.authorize(ctx, c.Key, true)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	c, err = canonicalCommand(c, pa.EditOperation, a.PrincipalID, settings)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	if prior, e := s.replay(ctx, c); e != nil || prior != nil {
		if e != nil {
			return pa.Bot{}, pa.Receipt{}, e
		}
		bot, e := s.opts.Repository.Bot(ctx, c.Key)
		return bot, *prior, e
	}
	if settings.Roster != nil && settings.Roster.NewSession {
		if settings.Roster.DesignateLead || settings.Roster.Pinned != nil || settings.Roster.Section != nil {
			return pa.Bot{}, pa.Receipt{}, serviceFailure(pa.Invalid, "new_session")
		}
		resetter, ok := s.opts.Runtime.(SessionResetter)
		if !ok {
			return pa.Bot{}, pa.Receipt{}, serviceFailure(pa.Unsupported, "new_session")
		}
		if _, err = authorizeEffect(ctx, s, c.Key, true, a); err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
		r, err := resetter.NewSession(ctx, c, settings.ExpectedVersion)
		if err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
		bot, err := s.opts.Repository.Bot(ctx, c.Key)
		return bot, r, err
	}
	// An edit that names its base is rebased on the Bot read for each attempt;
	// a turn or memory write that lands between that read and the commit
	// advances the version only, so the attempt is repeated, a bounded number
	// of times, against a fresh read. The slow configuration and extension
	// probes are not repeated when the rebased result still matches what they
	// accepted, so a retry costs a read and a commit.
	var validated *pa.Bot
	for attempt := 1; ; attempt++ {
		next, r, err := editOnce(ctx, s, c, a, settings, &validated)
		if err == nil || settings.Base == nil || attempt >= pa.MaxSettingsRebaseAttempts || pa.Code(err) != pa.StaleVersion || pa.SettingsConflicts(err) != nil {
			return next, r, err
		}
	}
}

// sameProbedSettings reports whether the configuration and extension probes
// that accepted one result also cover the other.
func sameProbedSettings(a, b pa.Bot) bool {
	return a.Agent == b.Agent && a.LoginProfile == b.LoginProfile && pa.SameRuntimeSettings(a.RuntimeSettings, b.RuntimeSettings) && pa.SameExtensions(a.Extensions, b.Extensions)
}

func editOnce(ctx context.Context, s *Service, c pa.Command, a Authority, settings pa.EditBot, validated **pa.Bot) (pa.Bot, pa.Receipt, error) {
	bot, err := s.opts.Repository.Bot(ctx, c.Key)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	if settings.NameOnly {
		settings.Appearance, settings.Instructions = bot.Appearance, bot.Instructions.Text
	}
	settings, err = pa.RebaseEdit(bot, settings)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	next, err := pa.ApplyEdit(bot, settings)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	if pa.HasLoginSelection(next) {
		if err = validateLoginSelection(ctx, s, next); err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
	}
	// Validate every referenced identity before any model/configuration probe.
	// WithSelection checks again at the publication transaction after slow reads.
	if pa.HasLoginSelection(next) {
		if s.opts.LoginProfiles == nil {
			return pa.Bot{}, pa.Receipt{}, serviceFailure(pa.Unsupported, "login_profiles")
		}
		if err = s.opts.LoginProfiles.WithSelection(ctx, next, func() error { return nil }); err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
	}
	probed := *validated != nil && sameProbedSettings(**validated, next)
	if !probed && settings.RuntimeSettings != nil && !pa.SameRuntimeSettings(next.RuntimeSettings, bot.RuntimeSettings) {
		if err = validateConfiguration(ctx, s, next); err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
	}
	if !probed && settings.Extensions != nil {
		if err = validateExtensions(ctx, s, next); err != nil {
			return pa.Bot{}, pa.Receipt{}, err
		}
	}
	accepted := next
	*validated = &accepted
	next.UpdatedAt = s.opts.Clock().UTC()
	conversation, err := s.opts.Repository.Conversation(ctx, c.Key, bot.ConversationID)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	fence := pa.Fence{Key: c.Key, Project: bot.Project, ConversationID: conversation.ID, BindingID: conversation.BindingID, Generation: conversation.Generation}
	summary := pa.BotSummary{Bot: next, Source: a.Source, Version: next.Version}
	a, err = authorizeEffect(ctx, s, c.Key, true, a)
	if err != nil {
		return pa.Bot{}, pa.Receipt{}, err
	}
	summary.Source = a.Source
	var r pa.Receipt
	commit := func() error {
		var e error
		r, e = s.opts.Repository.Commit(ctx, Mutation{Command: c, ExpectedVersion: bot.Version, Bot: &next, DesignateLead: settings.Roster != nil && settings.Roster.DesignateLead,
			Receipt: pa.Receipt{ID: s.opts.ID(), Command: c, State: pa.EffectAccepted, ResourceID: bot.Key.BotID},
			Events:  []pa.Event{{Version: pa.ContractVersion, ID: s.opts.ID(), Fence: fence, Kind: pa.BotUpdated, At: next.UpdatedAt, Bot: &summary}}})
		return e
	}
	if s.opts.LoginProfiles != nil {
		err = s.opts.LoginProfiles.WithSelection(ctx, next, commit)
	} else if pa.HasLoginSelection(next) {
		err = serviceFailure(pa.Unsupported, "login_profiles")
	} else {
		err = commit()
	}
	return next, r, err
}
