package configops

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// SessionSkills answers the slash menu: the skills this particular
// session can invoke (skills.schema.json).
//
// **Read level.** It names commands and one line of description each; it
// types nothing, runs nothing a skill contains, and sends no path and no
// SKILL.md body, which is why the Swift app lets a paired phone read it.
//
// Claude's are read from its working directory, Codex's from the catalog in
// its own rollout — the key carries the assistant as well as the place,
// because one key for both would hand a Codex session Claude's skills, a wrong
// answer served quickly.
func (s *Service) SessionSkills(w http.ResponseWriter, r *http.Request, id string) {
	if !s.runtime.AdmitPinnedTarget(w, r, id) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.runtime.FindSessionForRead(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	home, _ := os.UserHomeDir()
	var key string
	var read func() daemonports.SkillMenuReading
	switch item.Assistant {
	case session.AssistantClaude:
		// No working directory is this daemon not knowing where the session
		// is, the Swift route's 404, not a session with no skills.
		if strings.TrimSpace(item.CWD) == "" {
			httptransport.WriteRefusal(w, http.StatusNotFound, "not_found",
				"Could not find that session's working directory")
			return
		}
		if s.skillMenu == nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "claude\x00" + item.CWD
		read = func() daemonports.SkillMenuReading { return s.skillMenu.Claude(item.CWD, home) }
	case session.AssistantCodex:
		if s.skillMenu == nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "codex\x00" + item.ConversationID + "\x00" + item.CWD
		read = func() daemonports.SkillMenuReading {
			var reading daemonports.SkillMenuReading
			if item.ConversationID != "" {
				if path := transcript.CodexPath(home, item.ConversationID); path != "" {
					reading = s.skillMenu.Codex(path, home)
				}
			}
			return s.skillMenu.WithCodexPrompts(reading, home)
		}
	case session.AssistantAntigravity:
		if strings.TrimSpace(item.CWD) == "" {
			httptransport.WriteRefusal(w, http.StatusNotFound, "not_found",
				"Could not find that session's working directory")
			return
		}
		if s.skillMenu == nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "antigravity\x00" + item.CWD
		read = func() daemonports.SkillMenuReading { return s.skillMenu.Antigravity(item.CWD, home) }
	default:
		if !s.runtime.AdmitPinnedTarget(w, r, id) {
			return
		}
		writeSkills(w, daemonports.SkillMenuReading{Skills: []daemonports.SkillMenuEntry{}}, time.Now())
		return
	}
	reading, at := s.skillMenu.Get(key, read)
	if !s.runtime.AdmitPinnedTarget(w, r, id) {
		return
	}
	writeSkills(w, reading, at)
}

func writeSkills(w http.ResponseWriter, r daemonports.SkillMenuReading, at time.Time) {
	reply := contract.SkillsReply{
		Skills:     make([]contract.AssistantSkill, 0, len(r.Skills)),
		ObservedAt: float64(at.UnixMilli()) / 1000,
		Truncated:  r.Truncated,
	}
	for _, sk := range r.Skills {
		reply.Skills = append(reply.Skills, contract.AssistantSkill{
			Name:        sk.Name,
			Description: sk.Description,
			Source:      contract.SkillSource(sk.Source),
			Invocation:  sk.Invocation,
		})
	}
	httptransport.WriteJSON(w, reply)
}

// SkillsReading is the `cache.session_skills` row. A server built without the
// cache has asked for nobody's skills, which is a known zero.
func (s *Service) SkillsReading() capacity.Reading {
	if s.skillMenu == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked for a session's skills"}
	}
	return s.skillMenu.Reading()
}
