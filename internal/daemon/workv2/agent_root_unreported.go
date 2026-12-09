package workv2

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/release"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const (
	rootUnreportedStuckLimit = 15 * time.Minute
	rootUnreportedTailLimit  = 1024
)

type rootReminderCandidate struct {
	assignment model.RootAssignment
	row        session.Session
	conditions model.RootReminderConditions
}

// SweepRootReminders looks for live Roots that owe a work report.
func (s *automaticClose) SweepRootReminders(ctx context.Context, rows []session.Session, now time.Time) {
	live := make(map[string]session.Session, len(rows))
	var terminals []string
	for _, row := range rows {
		if row.Observation.Freshness == session.FreshnessCurrent && row.ConversationID != "" && row.IsAssistant() {
			live[row.ID] = row
			terminals = append(terminals, row.ID)
		}
	}
	roots, err := botsvc.RootAssignmentsForTerminals(ctx, s.ports.Broker.Ledger.RootSweepJournal(), terminals)
	if err != nil {
		log.Printf("Bot Root reminders: assignment inventory unavailable: %v", err)
		return
	}
	var candidates []rootReminderCandidate
	var subjects []string
	priorIdle := s.workClose.rootIdleSince
	s.workClose.rootIdleSince = make(map[string]time.Time)
	for _, a := range roots {
		if a.BotOwner == nil || a.BotOwner.DeliveredAt != 0 || a.Closure != nil || a.Executor == nil || a.State != model.AssignmentBriefed {
			continue
		}
		row := live[a.Executor.TerminalID]
		start := time.Unix(a.BriefedAt, 0)
		if !botsvc.RootExecutorMatchesWithProcessStart(a, row, s.ports.Broker.Host.ProcessStartTime) {
			continue
		}
		var idleSince time.Time
		if row.State == session.StateIdle && a.BotOwner.Reminders&model.RootUnreportedIdle == 0 {
			key := a.ID + "/" + row.ConversationID
			idleSince = priorIdle[key]
			if idleSince.IsZero() || row.Activity.Known() && row.Activity.At.After(idleSince) {
				idleSince = now
			}
			s.workClose.rootIdleSince[key] = idleSince
		}
		if now.Sub(start) < workAutoCloseIdleLimit {
			continue
		}
		candidates = append(candidates, rootReminderCandidate{a, row, rootReminderActivity(row, start, idleSince, now) &^ a.BotOwner.Reminders})
		subjects = append(subjects, row.ID)
	}
	if len(candidates) == 0 {
		return
	}
	reports, err := s.ports.Store.LatestEvents(ctx, daemonports.EventSessionDelivered, subjects)
	if err != nil {
		log.Printf("Bot Root reminders: report receipts unavailable: %v", err)
		return
	}
	var probes []rootReminderProbe
	dev, err := release.ParseVersion(s.ports.Close.Version())
	var devCommit string
	if err == nil && dev.IsDev() {
		devCommit = strings.TrimPrefix(dev.Pre, release.DevPre)
		if rel := s.ports.Close.RunningCommit(); rel != "" {
			if stamp := rel; orchestrator.WorkReportCommit(stamp) {
				devCommit = stamp
			}
		}
	}
	for i, c := range candidates {
		if botsvc.RootHasReport(c.assignment, c.row.ConversationID, reports[c.row.ID]) {
			candidates[i].conditions = 0
			continue
		}
		if c.assignment.BotOwner.Reminders&model.RootUnreportedLanded == 0 {
			probes = append(probes, rootReminderProbe{i, c.assignment.ID + "/origin", "refs/remotes/origin/main", ""})
			if devCommit != "" {
				probes = append(probes, rootReminderProbe{i, c.assignment.ID + "/dev", devCommit, s.ports.Close.Version()})
			}
		}
	}
	// Use one ancestry proof on each sweep, rotating across both Roots and
	// targets. Never fetch or run Git during the opening grace.
	sort.Slice(probes, func(i, j int) bool { return probes[i].key < probes[j].key })
	var evidence rootReminderProbe
	var commit string
	if len(probes) > 0 {
		i := sort.Search(len(probes), func(i int) bool { return probes[i].key > s.workClose.reminderCursor })
		evidence = probes[i%len(probes)]
		s.workClose.reminderCursor = evidence.key
		commit = s.proveRootReminderLanding(ctx, candidates[evidence.index], evidence)
		if commit != "" {
			candidates[evidence.index].conditions |= model.RootUnreportedLanded
		}
	}
	for i, c := range candidates {
		if c.conditions == 0 || ctx.Err() != nil {
			continue
		}
		d := botsvc.RootReminder{AssignmentID: c.assignment.ID, Conversation: c.row.ConversationID, State: c.row.State,
			Conditions: c.conditions, At: now, Language: s.ports.Close.ReminderLanguage(), Tail: s.rootReminderTail(c.row)}
		if i == evidence.index {
			d.Commit = commit
			if commit != "" {
				d.DevVersion = evidence.version
			}
		}
		if err := botsvc.RecordRootReminder(ctx, s.ports.Broker.Ledger.RootSweepJournal(), s.ports.Broker.Ledger.Now, d); err != nil {
			log.Printf("Bot Root %s reminder receipt: %v", c.assignment.ID, err)
		}
	}
}

func rootReminderActivity(row session.Session, start, idleSince, now time.Time) model.RootReminderConditions {
	if !idleSince.IsZero() && now.Sub(idleSince) >= workAutoCloseIdleLimit {
		return model.RootUnreportedIdle
	}
	if row.State == session.StateWorking && row.Activity.Known() &&
		now.Sub(start) >= rootUnreportedStuckLimit && now.Sub(row.Activity.At) >= rootUnreportedStuckLimit {
		return model.RootUnreportedStuck
	}
	return 0
}

func (s *automaticClose) rootReminderTail(row session.Session) string {
	page, err := s.ports.SessionTail(row)
	if err == nil {
		for i := len(page.Entries) - 1; i >= 0; i-- {
			entry := page.Entries[i]
			if entry.Kind != transcript.KindAssistant {
				continue
			}
			if text := daemonports.ScrubText(entry.Text); text != "" {
				if len(text) > rootUnreportedTailLimit {
					text = strings.ToValidUTF8(text[len(text)-rootUnreportedTailLimit:], "")
				}
				return strings.TrimSpace(text)
			}
		}
	}
	return daemonports.CapBytes(daemonports.ScrubText(row.Line), rootUnreportedTailLimit)
}

type rootReminderProbe struct {
	index                int
	key, target, version string
}

func (s *automaticClose) proveRootReminderLanding(ctx context.Context, c rootReminderCandidate, probe rootReminderProbe) string {
	g := s.ports.Close.Git()
	if g == nil {
		return ""
	}
	a := c.assignment
	repo, err := filepath.EvalSymlinks(a.ProjectDir)
	if err != nil {
		return ""
	}
	if id := a.BotOwner.BoardItemID; id != "" && probe.version == "" {
		rows, err := s.ports.Store.Tasks.Broker.RootLandings(ctx, id, ledger.WorkV2RootLandingLimit)
		if err == nil {
			for _, landed := range rows {
				if landed.SessionID == c.row.ConversationID && landed.Repository == repo &&
					landed.Target == "main" && landed.Remote == "origin" && landed.RecordedAt.Unix() >= a.BriefedAt {
					return landed.Commit
				}
			}
		}
	}
	commit := s.rootWorktreeCommit(ctx, c, repo)
	if commit == "" {
		return ""
	}
	if onTarget, err := g.IsAncestor(ctx, repo, commit, probe.target); err == nil && onTarget {
		return commit
	}
	return ""
}

func (s *automaticClose) rootWorktreeCommit(ctx context.Context, c rootReminderCandidate, repo string) string {
	g := s.ports.Close.Git()
	trees, err := g.Worktrees(ctx, repo)
	if err != nil {
		return ""
	}
	holder, err := filepath.EvalSymlinks(filepath.Join(s.ports.Close.StateDir, "root-worktrees"))
	if err != nil {
		return ""
	}
	for _, tree := range trees {
		if tree.Prunable {
			continue
		}
		path, err := filepath.EvalSymlinks(tree.Path)
		if err != nil || filepath.Dir(path) != holder {
			continue
		}
		raw, err := os.ReadFile(path + ".owner.json")
		if err != nil {
			continue
		}
		var owner struct {
			Kind, Repository, Path, Base, Session, Terminal string
			CreatedAt                                       int64 `json:"created_at"`
		}
		if json.Unmarshal(raw, &owner) != nil || owner.Kind != "root_checkout" || owner.Repository != repo ||
			owner.Path != path || !orchestrator.WorkReportCommit(owner.Base) ||
			owner.CreatedAt < c.assignment.BriefedAt ||
			(owner.Session != c.row.ConversationID && (owner.Session != "" || owner.Terminal != c.row.ID)) {
			continue
		}
		if commit, err := g.WorktreeCommitSince(ctx, path, owner.CreatedAt); err == nil &&
			orchestrator.WorkReportCommit(commit) && commit != owner.Base {
			return commit
		}
	}
	return ""
}
