package http

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// skillsPath recognises GET /v1/sessions/{id}/skills and returns the id.
func skillsPath(r *http.Request) (string, bool) {
	return sessionVerbIs(r, "skills", http.MethodGet)
}

// sessionSkillsRoute answers the slash menu: the skills this particular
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
func (s *Server) sessionSkillsRoute(w http.ResponseWriter, r *http.Request, id string) {
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.actions().FindForRead(ctx, id)
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	home, _ := os.UserHomeDir()
	var key string
	var read func() SkillMenuReading
	switch item.Assistant {
	case session.AssistantClaude:
		// No working directory is this daemon not knowing where the session
		// is, the Swift route's 404, not a session with no skills.
		if strings.TrimSpace(item.CWD) == "" {
			writeRefusal(w, http.StatusNotFound, "not_found",
				"Could not find that session's working directory")
			return
		}
		if s.skillMenu == nil {
			writeRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "claude\x00" + item.CWD
		read = func() SkillMenuReading { return s.skillMenu.Claude(item.CWD, home) }
	case session.AssistantCodex:
		if s.skillMenu == nil {
			writeRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "codex\x00" + item.ConversationID + "\x00" + item.CWD
		read = func() SkillMenuReading {
			var reading SkillMenuReading
			if item.ConversationID != "" {
				if path := transcript.CodexPath(home, item.ConversationID); path != "" {
					reading = s.skillMenu.Codex(path, home)
				}
			}
			return s.skillMenu.WithCodexPrompts(reading, home)
		}
	case session.AssistantAntigravity:
		if strings.TrimSpace(item.CWD) == "" {
			writeRefusal(w, http.StatusNotFound, "not_found",
				"Could not find that session's working directory")
			return
		}
		if s.skillMenu == nil {
			writeRefusal(w, http.StatusServiceUnavailable, "unavailable", "The skill menu is not configured.")
			return
		}
		key = "antigravity\x00" + item.CWD
		read = func() SkillMenuReading { return s.skillMenu.Antigravity(item.CWD, home) }
	default:
		if !s.admitPinnedTarget(w, r, id) {
			return
		}
		writeSkills(w, SkillMenuReading{Skills: []SkillMenuEntry{}}, time.Now())
		return
	}
	reading, at := s.skillMenu.Get(key, read)
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	writeSkills(w, reading, at)
}

func writeSkills(w http.ResponseWriter, r SkillMenuReading, at time.Time) {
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
	writeJSON(w, reply)
}

// skillsReading is the `cache.session_skills` row. A server built without the
// cache has asked for nobody's skills, which is a known zero.
func (s *Server) skillsReading() capacity.Reading {
	if s.skillMenu == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked for a session's skills"}
	}
	return s.skillMenu.Reading()
}
