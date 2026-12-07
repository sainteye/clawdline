package sessions

import (
	"context"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	personas "github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// startReading is one look at the machine for one request: the places list's
// live directories, and which recorded conversations are open now.
type startReading struct {
	live       []string
	openClaude map[string]bool
	openCodex  map[string]bool
}

func (s *sessionCore) readForStart(ctx context.Context) startReading {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.startReadingFrom(s.freshReading(ctx))
}

// startReadingFrom is readForStart over a reading the caller already took.
func (s *sessionCore) startReadingFrom(inv session.Inventory) startReading {
	out := startReading{openClaude: map[string]bool{}, openCodex: map[string]bool{}}
	for _, item := range inv.Sessions {
		if !item.IsAssistant() {
			continue
		}
		if item.CWD != "" {
			out.live = append(out.live, item.CWD)
		}
		if item.ConversationID == "" {
			continue
		}
		switch item.Assistant {
		case session.AssistantClaude:
			path := s.recordPath(item)
			if path == "" {
				continue
			}
			if resolved, err := filepath.EvalSymlinks(path); err == nil {
				path = resolved
			}
			out.openClaude[path] = true
		case session.AssistantCodex:
			out.openCodex[item.ConversationID] = true
		}
	}
	return out
}

func (s *sessionCore) starter(reading startReading) app.Starter {
	var squadRepo app.StarterSquadRepository
	if st := s.runtime.Store; st != nil {
		squadRepo = squadstore.NewLaunch(st.DB())
	}
	return app.Starter{
		Places: func(ctx context.Context) []projects.Place { return s.runtime.Core.ListProjectPlaces(reading.live, 40) },
		Terminal: func() projects.TerminalChoice {
			values, err := nextconfig.Open(s.dir).Read()
			if err != nil {
				return projects.TerminalAuto
			}
			choice, _ := values.String("terminal")
			return projects.ParseTerminalChoice(choice)
		},
		Launcher: s.personLauncher(),
		Past: func(ctx context.Context, place projects.Place, assistant string) []projects.Past {
			return s.past(ctx, place, assistant, reading, 200)
		},
		VerifyPast: func(ctx context.Context, place projects.Place, assistant, id string) (bool, error) {
			if projects.OwnedAssistant(assistant) {
				return false, app.StartRefusal{Status: http.StatusConflict, Code: "provider_integration_unavailable",
					Message: "Antigravity Session identity and interactive readiness have not been verified on this machine."}
			}
			if assistant == projects.AssistantCodex {
				found, err := projects.CodexConversation(ctx, place, id)
				if err != nil {
					return false, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "codex_unavailable", Message: "Codex history could not be read. Retry the request."}
				}
				return found, nil
			}
			for _, row := range s.past(ctx, place, assistant, reading, 200) {
				if row.ID == id {
					return true, nil
				}
			}
			return false, nil
		},
		Recorded:             projects.Recorded,
		PersonaDir:           personas.Dir(s.dir),
		Squad:                squadRepo,
		SquadDir:             s.dir,
		ResolveSquadSnapshot: s.runtime.Core.ResolveSquadSnapshot,
		Memory:               s.runtime.Core.MemoryLaunchText,
		PrepareWorkflow:      s.runtime.Core.PrepareWorkflow,
		// The broker's answer, so a session the person starts and one the
		// broker opens answer in the same language.
		Language: s.runtime.Core.SessionLanguage,
		GeminiStepExplanations: func() bool {
			values, err := nextconfig.Open(s.dir).Read()
			if err != nil {
				return true
			}
			return values.GeminiStepExplanations()
		},
		CodexSessionPermission: func() string {
			values, err := daemonports.SettingsFile(s.dir).Read()
			if err != nil {
				return projects.CodexSessionPermissionNative
			}
			return values.CodexSessionPermission()
		},
		DefaultReasoningEffort: func(assistant string) string {
			values, err := nextconfig.Open(s.dir).Read()
			if err != nil {
				return ""
			}
			return nextconfig.DefaultEffort(values, assistant)
		},
		DefaultModel: func(assistant string) string {
			values, err := nextconfig.Open(s.dir).Read()
			if err != nil {
				return ""
			}
			return nextconfig.DefaultModel(values, assistant)
		},
	}
}

// past is StartPoints.past(in:assistant:limit:). A Codex index that cannot be
// asked is an empty list, as it is in the Swift app.
func (s *sessionCore) past(ctx context.Context, place projects.Place, assistant string, reading startReading, limit int) []projects.Past {
	if projects.OwnedAssistant(assistant) {
		return nil // No caller may substitute Claude's history for this provider.
	}
	rootTitles := map[string]ownrecords.BoardTitle{}
	queriedRootTitle := map[string]bool{}
	loggedRootTitleError := false
	rootTitle := func(id string) ownrecords.BoardTitle {
		if queriedRootTitle[id] {
			return rootTitles[id]
		}
		queriedRootTitle[id] = true
		titles, err := s.runtime.Core.BoardTitles(ctx, place.Path, assistant, []string{id}, nil)
		if err != nil && !loggedRootTitleError {
			log.Printf("places: Root Assignment titles for %s: %v", place.ID, err)
			loggedRootTitleError = true
		}
		rootTitles[id] = titles[id]
		return titles[id]
	}
	orchestratorTitle := func(id string) string { return rootTitle(id).Label }
	agentNamed := func(id string) bool { return rootTitle(id).AgentNamed }
	snap := s.withOwnSessionTitles(ownrecords.Snapshot{}, time.Now())
	manual := func(id, custom string) string {
		if !snap.TitlesKnown {
			return ""
		}
		return manualConversationTitle(snap.Titles, id, custom)
	}
	if assistant == projects.AssistantCodex {
		rows, err := projects.CodexPast(ctx, place, reading.openCodex,
			projects.PastTitles{Orchestrator: orchestratorTitle, AgentNamed: agentNamed, Manual: manual}, limit)
		if err != nil {
			log.Printf("places: codex history for %s: %v", place.ID, err)
			return []projects.Past{}
		}
		return rows
	}
	titles := projects.PastTitles{
		Recorded:     pastTitles.Read,
		Orchestrator: orchestratorTitle,
		AgentNamed:   agentNamed,
		Manual:       manual,
		Automatic: func(id string) string {
			if !snap.TitlesKnown {
				return ""
			}
			found := ""
			for _, row := range snap.Titles {
				if row.Automatic && row.SessionID != nil && *row.SessionID == id {
					found = row.Title
				}
			}
			return found
		},
	}
	return projects.ClaudePast(place, reading.openClaude, titles, limit, 400)
}

type swiftTitle = ownrecords.SessionTitle

// manualConversationTitle is Config.sessionTitle(conversationID:): the last
// typed name for that conversation, unless a `/rename` has superseded it.
func manualConversationTitle(rows []swiftTitle, id, custom string) string {
	var hit *swiftTitle
	for i := range rows {
		if !rows[i].Automatic && rows[i].SessionID != nil && *rows[i].SessionID == id {
			hit = &rows[i]
		}
	}
	if hit == nil {
		return ""
	}
	if hit.SeenTranscriptPath != nil {
		seen := ""
		if hit.SeenCustomTitle != nil {
			seen = *hit.SeenCustomTitle
		}
		if seen != custom {
			return ""
		}
	}
	return hit.Title
}

// personLauncher is daemonports.NewSessionLauncher with this daemon's warm shells: a Session a
// person starts may take a login shell already waiting in its directory. The
// broker's launcher stays cold — a child's worktree is never started in twice.
func (s *sessionCore) personLauncher() terminal.Launcher {
	l := daemonports.NewSessionLauncher()
	l.Warm = s.WarmShells()
	return l
}

// warmShells is this daemon's one record of warm shells, under the
// `warm_shells` setting.
func (s *sessionCore) newWarmShells() *terminal.WarmShells {

	w := terminal.NewWarmShells()
	w.Lang = owned.Machine{}.Lang
	w.Enabled = func() bool {
		values, err := daemonports.SettingsFile(s.dir).Read()
		return err != nil || values.WarmShells()
	}
	return w
}
