package sessions

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// sessionsPayload builds the one snapshot both the route and the event stream
// publish. They are the same payload, so they are the same code: two builders
// would drift, and the client would have no way to tell which one it got.
func (s *sessionCore) sessionsPayload(ctx context.Context) daemonports.SessionsSnapshot {
	return s.SnapshotFrom(ctx, s.reading(ctx))
}

// SnapshotFrom is that snapshot built from a reading the caller already
// took, for the broker's lists that need the reading itself beside the rows
// (orchestrator.go): one reading, so a row and the source completeness read
// with it are of the same moment.
func (s *sessionCore) SnapshotFrom(ctx context.Context, inv session.Inventory) daemonports.SessionsSnapshot {
	return s.sessionsPayloadRead(ctx, inv, s.sessionTasks)
}

// sessionLedgerRead reads the broker's tasks one build of the list projects
// from, for the sessions in a reading.
type sessionLedgerRead func(ctx context.Context, sessions []session.Session) ([]brokerstate.Record, []outboxsvc.Unreadable, error)

// sessionTasks is the part of the ledger the sessions can be told by
// (Broker.SessionTasks): the list is rebuilt every two seconds, and the whole
// history it used to read three times a build is thousands of finished tasks
// no row projects.
func (s *sessionCore) sessionTasks(ctx context.Context, sessions []session.Session) ([]brokerstate.Record, []outboxsvc.Unreadable, error) {
	if s.runtime.Core.SessionTasks == nil {
		return nil, nil, nil
	}
	terminals := make([]string, 0, len(sessions))
	for _, item := range sessions {
		terminals = append(terminals, item.ID)
	}
	return s.runtime.Core.SessionTasks(ctx, terminals)
}

// sessionsPayloadRead is SnapshotFrom with the tasks read by read.
func (s *sessionCore) sessionsPayloadRead(ctx context.Context, inv session.Inventory, read sessionLedgerRead) daemonports.SessionsSnapshot {
	// This daemon's own records get a clock of their own, and not what the
	// terminal scan left of the request's (daemonports.SessionRecordsContext).
	records, releaseRecords := daemonports.SessionRecordsContext(ctx)
	defer releaseRecords()

	// One reading of the broker's tasks for the whole build: what is owed,
	// the callbacks each root runs and the tasks the rows project are all
	// cut from it, so no two of them describe different moments.
	tasks, unreadableTasks, tasksErr := read(records, inv.Sessions)

	// One reading of what is owed, for the whole list, against this same
	// reading of the sessions. Asking per row would ask the same question
	// eight times and let two rows disagree about the same moment. An
	// unreadable broker makes the projection incomplete, not wrong in one
	// place: it is carried as missing evidence rather than as zero.
	var owed []task.Obligation
	owedErr := tasksErr
	if tasksErr == nil && s.runtime.Core.OwedOf != nil {
		owed, owedErr = s.runtime.Core.OwedOf(tasks, unreadableTasks, inv.Sessions)
	}
	// The record set the projections read: this daemon's own, laid in below.
	// The retired Swift app's store is no longer read (docs/cutover.md §7).
	swift := ownrecords.Snapshot{}
	// And of this daemon's own machine role (W5): when it holds one, the
	// crown is drawn from it and from nothing else — one role, one source.
	// An unreadable role draws no crown.
	role, roleStatus, _ := s.runtime.Store.Tasks.Coord.Coordinator(records)
	ownRole := roleStatus == ledger.CoordinatorReady

	// Only assistant sessions are rows. A terminal running an ordinary shell is
	// not a session in this contract — the Swift app carries shells as an
	// attribute of the session that left them running, and publishing them as
	// rows of their own turned eight cards into eighteen, ten of which the
	// console could only describe as unreadable.
	items := make([]session.Session, 0, len(inv.Sessions))
	for _, item := range inv.Sessions {
		if item.IsAssistant() && !item.DiscoveryExcluded {
			items = append(items, item)
		}
	}
	lives := make([]ownrecords.Live, len(items))
	for i, item := range items {
		lives[i] = daemonports.SessionLive(item)
	}
	// A generation belongs to a verified process, not to this list read. A
	// failed source or database write leaves it absent rather than reusing the
	// last value as authority for a new action.
	var executionGenerations map[string]string
	if observe := s.runtime.Core.ObserveExecutions; observe != nil {
		executionGenerations = observe(records, inv, items, lives)
	}
	matches := identityMatchCounts(items)
	conversationMatches := map[string]int{}
	for _, item := range items {
		if item.ConversationID != "" {
			conversationMatches[item.ConversationID]++
		}
	}
	heavy := s.projectHeavyWork(records, tasks, unreadableTasks, tasksErr)
	// One database read for the entire fleet. An error leaves the count
	// unknown on every row, rather than turning it into zero.
	attentionCounts, attentionErr := s.runtime.Store.Work.Workflow.OpenHumanInterventionCounts(records)
	s.rememberScreen(items)
	epicParents := s.epicParents(records, items)

	// One Board reading of what each conversation delivered and the person has
	// not opened. Unreadable is carried to every row as unknown, never as none.
	var pending map[string]workstore.PendingAcceptance
	pendingErr := errBoardUnreadable
	if s.runtime.Store != nil {
		ids := make([]string, 0, len(items))
		for _, item := range items {
			if item.ConversationID != "" {
				ids = append(ids, item.ConversationID)
			}
		}
		pending, pendingErr = s.runtime.Store.Work.Items.WorkV2PendingAcceptanceForSessions(records, ids)
	}

	// This daemon's own tasks, waits, deliveries, handoffs and Feature Roots,
	// in the Swift store's shape, so the one set of rules reads both
	// (ownrecords.go). A source of ours that could not be read is evidence
	// missing for every row, as an unreadable Swift store is.
	var ownErr error
	if overlay := s.runtime.Core.OwnOverlayOf; overlay != nil {
		var own ownrecords.Own
		own, ownErr = overlay(records, lives, tasks, unreadableTasks, tasksErr)
		swift = swift.With(own)
	}
	// A delivery is historical. A later message typed by the person starts new
	// work, even when the terminal has already gone idle again. Read the run
	// ledger once for the fleet; sequence numbers order sends and receipts that
	// happened in the same second.
	runSubjects := make([]string, 0, len(items))
	deliverySubjects := make([]string, 0, len(items))
	for _, item := range items {
		runSubjects = append(runSubjects, item.ConversationID)
		deliverySubjects = append(deliverySubjects, item.ID)
	}
	runs, runsErr := s.runtime.Store.LatestEvents(records, app.EventRunLatest, runSubjects)
	deliveries, deliveriesErr := s.runtime.Store.LatestEvents(records, daemonports.SessionDeliveredEvent, deliverySubjects)
	responsibilities, responsibilityErr := sessionstore.New(s.runtime.Store.DB()).OpenSessionResponsibilities(records)
	openBySession := make(map[string][]sessionstore.SessionResponsibility)
	for _, item := range responsibilities {
		openBySession[item.Session] = append(openBySession[item.Session], item)
	}
	now := time.Now()
	// Names chosen in this daemon live in its own config.json and outrank the
	// retired app's read-only rows. They are laid onto the same projection so
	// the title ladder itself still has one implementation.
	swift = s.withOwnSessionTitles(swift, now)

	labels, botDispatches := s.projectSessionLabels(records, items, lives, swift)
	labelOf := func(id string) string { return labels[id] }

	// One generation for the whole snapshot, taken before the rows are built,
	// so every row's closeability names the same reading it arrived with.
	gen := daemonports.NextSessionGeneration()
	recapsOn := s.runtime.Core.Recap != nil
	rows := make([]daemonports.SessionRowWire, 0, len(items))
	for i, item := range items {
		row := s.sessionRow(rowInput{
			item:                item,
			live:                lives[i],
			label:               labels[item.ID],
			labelOf:             labelOf,
			matches:             matches[item.ID],
			swift:               swift,
			owed:                owed,
			owedErr:             owedErr,
			ownErr:              ownErr,
			closure:             openBySession[item.ConversationID],
			closureErr:          responsibilityErr,
			inv:                 inv,
			now:                 now,
			generation:          gen,
			executionGeneration: executionGenerations[item.ID],
			role:                role,
			ownRole:             ownRole,
			epicParent:          epicParents[string(item.Assistant)+"\x00"+item.ConversationID],
			acceptance:          rowAcceptance(item.ConversationID, pending, pendingErr),
			latestRun:           runs[item.ConversationID],
			latestRunErr:        runsErr,
			latestDelivery:      deliveries[item.ID],
			latestDeliveryErr:   deliveriesErr,
		})
		row.BotDispatch = botDispatches[item.ID]
		if recapsOn {
			row.Recap = s.runtime.Core.Recap(item)
		}
		// Every list reads what a Session waits for from the row, never from a
		// task collection of its own: the Cloud lists do not have one.
		if len(row.Waiting) > 0 && heavy.WaitTargets != nil {
			row.WaitingFor, row.WaitingForOmitted = heavy.WaitTargets(records, row.Waiting, labels)
		}
		if attentionErr == nil && item.ConversationID != "" && conversationMatches[item.ConversationID] == 1 &&
			row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent &&
			(item.Binding == session.BindingCommandLine || item.Binding == session.BindingOpenFile ||
				item.Binding == session.BindingLiveTitle || item.Binding == session.BindingRegistry) {
			count := attentionCounts[item.ConversationID]
			row.AttentionCount = &count
		}
		if heavy.Work != nil && item.ConversationID == heavy.Conversation && conversationMatches[heavy.Conversation] == 1 &&
			row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent {
			row.HeavyWork = heavy.Work
		}
		row.BackgroundReading = "unavailable"
		if heavy.CallbacksKnown && item.ConversationID != "" && conversationMatches[item.ConversationID] == 1 && row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent {
			row.BackgroundReading = "complete"
			jobs := heavy.Callbacks[item.ConversationID]
			if len(jobs) > brokerstate.MaxCallbacksPerRoot {
				row.BackgroundOmitted = int64(len(jobs) - brokerstate.MaxCallbacksPerRoot)
				jobs = jobs[:brokerstate.MaxCallbacksPerRoot]
			}
			row.Shells = append(row.Shells, jobs...)
		}

		if item.State == session.StateWorking && item.Line != "" {
			at := item.Observation.ObservedAt
			if at.IsZero() {
				at = inv.ObservedAt
			}
			row.WorkingSince = s.turns.since(item.ID, item.Line, at)
		}
		rows = append(rows, row)
	}
	s.turns.keep(rows)

	return daemonports.SessionsSnapshot{
		At:       now.Unix(),
		Sessions: rows,
		Scan: contract.Scan{
			Epoch:      daemonports.SessionEpoch(),
			Generation: gen,
			Complete:   inv.Complete,
			Notes:      append([]string(nil), inv.Notes...),
			Provenance: inv.Provenance,
			// An empty list is only authoritative when the reading was
			// complete. Saying so here is what stops a client from treating a
			// failed scan as "every session went away".
			// A source turned off was not looked at, so an empty list says
			// nothing about it either.
			EmptyAuthoritative: inv.Complete && len(inv.DisabledSources) == 0 && len(rows) == 0,
			Completed: contract.ScanCompleted{
				Sequence: gen,
				Complete: inv.Complete,
			},
			Source: wireInventoryObservation(inv),
			// Each source's own answer travels beside the AND. A reader
			// deciding whether a session it remembers is really gone needs the
			// answer of the source that would have seen it: the AND is false
			// whenever any source failed, so on its own it would make every
			// absence unprovable and nothing could ever be tombstoned.
			Sources: scanSources(inv.Sources, inv.Gaps, inv.DisabledSources),
		},
	}
}

func (s *sessionCore) projectSessionLabels(records context.Context, items []session.Session, lives []ownrecords.Live, swift ownrecords.Snapshot) (map[string]string, map[string]*contract.SessionBotDispatch) {
	// Names first, because a coordination wait names the sessions on either
	// side of it by the label this list gives them.
	labels := make(map[string]string, len(items))
	botDispatches := make(map[string]*contract.SessionBotDispatch)
	projectHeaders := make(map[string]*contract.SessionBotDispatchProject)
	legacyBots := make(map[pa.BotKey]pa.Bot)
	for i, item := range items {
		project := ""
		if icons := s.projectIcons(); icons != nil {
			project = icons.Label(item.CWD)
		}
		if project == "" && item.CWD != "" {
			project = filepath.Base(item.CWD)
		}
		titles := swift.TitleOf(lives[i], item.CustomTitle, lives)
		labels[item.ID] = daemonports.SessionRowLabel(item, titles, project)
		if dispatch := titles.BotDispatch; dispatch != nil {
			name := strings.TrimSpace(dispatch.Name)
			appearance := dispatch.Appearance
			hasDispatcher := dispatch.Key.BotID != "" && dispatch.Key.MachineID != ""
			if hasDispatcher && (name == "" || appearance == (pa.Appearance{})) {
				// Older tasks may only have the source key. Resolve each
				// visible dispatcher at most once per list build.
				bot, known := legacyBots[dispatch.Key]
				if !known {
					bot, _ = s.runtime.Core.LookupDispatchBot(records, dispatch.Key)
					legacyBots[dispatch.Key] = bot
				}
				if name == "" {
					name = strings.TrimSpace(bot.Name)
				}
				if appearance == (pa.Appearance{}) {
					appearance = bot.Appearance
				}
			}
			projected := &contract.SessionBotDispatch{
				Name: name, TaskTitle: dispatch.TaskTitle,
				Project: s.botDispatchProject(projectHeaders, dispatch.ProjectDir),
			}
			if hasDispatcher {
				key := pahttp.WireBotKey(dispatch.Key)
				projected.Dispatcher = &key
			}
			if pa.ValidateAppearance(appearance) == nil {
				wire := pahttp.WireAppearance(appearance)
				projected.Appearance = &wire
			}
			botDispatches[item.ID] = projected
		}
	}
	return labels, botDispatches
}

func (s *sessionCore) epicParents(records context.Context, items []session.Session) map[string]workstore.EpicRootParent {
	// The assignment actor is the stable source of Epic ancestry. A missing
	// Board reading leaves a Root independent instead of inventing a parent.
	epicParents := map[string]workstore.EpicRootParent{}
	if s.runtime.Store != nil {
		byAssistant := map[string][]string{}
		for _, item := range items {
			if item.ConversationID != "" && item.Assistant != "" {
				byAssistant[string(item.Assistant)] = append(byAssistant[string(item.Assistant)], item.ConversationID)
			}
		}
		for assistant, ids := range byAssistant {
			parents, err := s.runtime.Store.Work.Assignments.WorkV2EpicRootParentsForSessions(records, assistant, ids)
			if err != nil {
				continue
			}
			for conversation, parent := range parents {
				epicParents[assistant+"\x00"+conversation] = parent
			}
		}
	}

	return epicParents
}
