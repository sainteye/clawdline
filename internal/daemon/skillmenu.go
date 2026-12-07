package daemon

import (
	"time"

	"github.com/sainteye/clawdline/internal/adapters/skillmenu"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

type skillMenuAdapter struct {
	cache *skillmenu.Cache
}

func NewSkillMenuAdapter() daemonports.SkillMenuPort {
	return &skillMenuAdapter{cache: skillmenu.NewCache()}
}

func toSkillMenuReading(r skillmenu.Reading) daemonports.SkillMenuReading {
	skills := make([]daemonports.SkillMenuEntry, 0, len(r.Skills))
	for _, s := range r.Skills {
		skills = append(skills, daemonports.SkillMenuEntry{
			Name:        s.Name,
			Description: s.Description,
			Source:      string(s.Source),
			Invocation:  s.Invocation,
		})
	}
	return daemonports.SkillMenuReading{Skills: skills, Truncated: r.Truncated}
}

func fromSkillMenuReading(r daemonports.SkillMenuReading) skillmenu.Reading {
	skills := make([]skillmenu.Skill, 0, len(r.Skills))
	for _, s := range r.Skills {
		skills = append(skills, skillmenu.Skill{
			Name:        s.Name,
			Description: s.Description,
			Source:      skillmenu.Source(s.Source),
			Invocation:  s.Invocation,
		})
	}
	return skillmenu.Reading{Skills: skills, Truncated: r.Truncated}
}

func (a *skillMenuAdapter) Get(key string, read func() daemonports.SkillMenuReading) (daemonports.SkillMenuReading, time.Time) {
	r, at := a.cache.Get(key, func() skillmenu.Reading { return fromSkillMenuReading(read()) })
	return toSkillMenuReading(r), at
}

func (a *skillMenuAdapter) SetLimit(limit int64) { a.cache.SetLimit(limit) }

func (a *skillMenuAdapter) Reading() capacity.Reading { return a.cache.Reading() }

func (a *skillMenuAdapter) Claude(cwd, home string) daemonports.SkillMenuReading {
	return toSkillMenuReading(skillmenu.Claude(cwd, home))
}

func (a *skillMenuAdapter) Codex(rolloutPath, home string) daemonports.SkillMenuReading {
	return toSkillMenuReading(skillmenu.Codex(rolloutPath, home))
}

func (a *skillMenuAdapter) WithCodexPrompts(reading daemonports.SkillMenuReading, home string) daemonports.SkillMenuReading {
	return toSkillMenuReading(skillmenu.WithCodexPrompts(fromSkillMenuReading(reading), home))
}

func (a *skillMenuAdapter) Antigravity(cwd, home string) daemonports.SkillMenuReading {
	return toSkillMenuReading(skillmenu.Antigravity(cwd, home))
}
