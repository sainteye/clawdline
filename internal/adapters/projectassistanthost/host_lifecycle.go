package projectassistanthost

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// resumeInterrupted recovers eligible turns and wakes senders with durable
// Bot replies once the host is enabled.
func (h *Host) resumeInterrupted(parent context.Context) {
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, h.o.Limits.CleanupTimeout*4)
	defer cancel()
	var keys, replySenders []pa.BotKey
	query := pa.ListBots{MachineID: h.o.MachineID, PageSize: pa.MaxPageRows}
	for {
		page, err := st.List(ctx, query)
		if err != nil {
			return
		}
		for _, bot := range page.Items {
			hasReply, err := st.HasPendingExchangeReply(ctx, bot.Bot.Key)
			if err == nil && hasReply {
				replySenders = append(replySenders, bot.Bot.Key)
			}
			pending, err := st.PendingTurns(ctx, bot.Bot.Key)
			if err != nil {
				continue
			}
			for _, turn := range pending {
				if turn.State == pa.TurnRunning || turn.State == pa.TurnWaitingPermission || turn.Steering ||
					turn.State == pa.TurnUnknown || pa.IsLeadCallTurn(turn) || pa.RestartRecoveryQueued(turn) ||
					pa.QueuedChatRestartWork(turn) && turn.Fence.BindingID != "" {
					keys = append(keys, bot.Bot.Key)
					break
				}
			}
		}
		if page.NextCursor == "" {
			break
		}
		query.Cursor = page.NextCursor
	}
	if len(keys) == 0 && len(replySenders) == 0 {
		return
	}
	// The runtime is otherwise built on first use; resuming is a use, so it
	// is built only when some Bot has a turn to resume.
	r, err := h.runtime()
	if err != nil {
		log.Printf("bots: interrupted turns were not resumed: %s", pa.Code(err))
		return
	}
	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}
		if err := r.Recover(ctx, key); err != nil {
			log.Printf("bots: could not recover chat work: %v", err)
		}
	}
	for _, key := range replySenders {
		if ctx.Err() != nil {
			return
		}
		r.Collaboration.ResumeExchangeReplies(key)
	}
}

// Repair already settled broker records missed by an older projection. This
// refreshes WorkLinks without scheduling a result review or performing a landing.
func (h *Host) reconcileSettledWork(parent context.Context) {
	h.mu.Lock()
	bridge := h.bridge
	h.mu.Unlock()
	if bridge == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, h.o.Limits.CleanupTimeout)
	defer cancel()
	after := ""
	for {
		ids, err := workRepairStore(h).SettledWorkRepairs(ctx, h.o.MachineID, after)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("bots: cannot read settled work for reconciliation: %v", err)
			}
			return
		}
		for _, id := range ids {
			record, _, err := h.o.Broker.Work.Ledger.Record(ctx, id)
			if err == nil {
				err = syncWork(ctx, h, orchestrator.AssistantWorkSnapshotOf(record))
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("bots: cannot reconcile settled work %s: %s", id, pa.Code(err))
			}
			after = id
		}
		if len(ids) < pa.MaxPageRows {
			break
		}
	}
	h.reconcileClosedRoots(ctx, bridge)
}

func (h *Host) reconcileClosedRoots(ctx context.Context, bridge *app.BrokerWorkBridge) {
	after := ""
	for {
		ids, err := workRepairStore(h).ClosedRootWorkRepairs(ctx, h.o.MachineID, after)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("bots: cannot read closed roots for reconciliation: %v", err)
			}
			return
		}
		for _, id := range ids {
			if err := bridge.ReconcileRoot(ctx, id); err != nil && ctx.Err() == nil {
				log.Printf("bots: cannot reconcile closed root %s: %s", id, pa.Code(err))
			}
			after = id
		}
		if len(ids) < pa.MaxPageRows {
			return
		}
	}
}

func (h *Host) Disable(ctx context.Context) error { return h.stop(ctx, false) }
func (h *Host) Close(ctx context.Context) error   { return h.stop(ctx, true) }
func (h *Host) stop(ctx context.Context, closeHost bool) error {
	if !h.transition.TryLock() {
		return failure(pa.ExecutionEffectUnknown, "host_transition")
	}
	defer h.transition.Unlock()
	ctx, cancel := context.WithTimeout(ctx, h.o.Limits.CleanupTimeout)
	defer cancel()
	h.mu.Lock()
	r := h.engine
	if closeHost && r != nil {
		r.SealForRestart()
	}
	h.enabled = false
	h.closed = h.closed || closeHost
	serverRegistry := h.serverRegistry
	serverBoot := h.serverBoot
	rooms := h.rooms
	profiles := h.profiles
	stop, done := h.routineStop, h.routineDone
	h.cleanupPending = h.store != nil
	h.mu.Unlock()
	var result error
	if extensions, ok := h.o.Extensions.(interface{ Suspend(context.Context) error }); ok {
		result = errors.Join(result, extensions.Suspend(ctx))
	}
	if profiles != nil {
		if closeHost {
			result = errors.Join(result, profiles.Close(ctx))
		} else {
			result = errors.Join(result, profiles.Suspend(ctx))
		}
	}
	if rooms != nil {
		rooms.CancelRooms()
	}
	if stop != nil {
		stop()
		select {
		case <-done:
			h.mu.Lock()
			h.routineStop = nil
			h.routineDone = nil
			h.mu.Unlock()
		case <-ctx.Done():
			result = failure(pa.ExecutionEffectUnknown, "routine_tick_cleanup")
		}
	}
	if serverRegistry != nil {
		if closeHost {
			result = errors.Join(result, serverRegistry.CloseForRestart(ctx, serverBoot))
		} else {
			result = errors.Join(result, serverRegistry.Close(ctx))
		}
	}
	if r != nil {
		if closeHost {
			result = errors.Join(result, r.CloseForRestart(ctx))
		} else {
			result = errors.Join(result, r.Close(ctx))
		}
	}
	if rooms != nil {
		rooms.Idle()
	}
	field := "execution"
	if closeHost {
		field = app.RestartField
	}
	result = errors.Join(result, h.quiesceFor(ctx, field))
	if result != nil {
		return errors.Join(failure(pa.ExecutionEffectUnknown, "host_cleanup"), result)
	}
	h.mu.Lock()
	if h.engine == r {
		h.engine = nil
	}
	h.cleanupPending = false
	h.permissionRecovery = false
	h.mu.Unlock()
	return nil
}

// One page at a time under the caller's SINGLE total cleanup deadline. There
// is no provider, actor allocation, retained cursor registry or background loop.
func (h *Host) quiesce(ctx context.Context) error { return h.quiesceFor(ctx, "execution") }

func (h *Host) quiesceFor(ctx context.Context, field string) error {
	return h.visitBotHistory(ctx, func(st *featurestore.Store, bot pa.BotSummary) error {
		return app.QuiesceHistoryFor(ctx, st, h.o.Clock, h.o.ID, bot.Bot.Key, field)
	})
}

func (h *Host) recoverPermissionWaits(ctx context.Context) error {
	return h.visitBotHistory(ctx, func(st *featurestore.Store, bot pa.BotSummary) error {
		if bot.PendingPermissions == 0 && bot.Status != "needsInput" {
			return nil
		}
		return app.RecoverPermissionWaits(ctx, st, h.o.Clock, h.o.ID, bot.Bot.Key)
	})
}

func (h *Host) visitBotHistory(ctx context.Context, visit func(*featurestore.Store, pa.BotSummary) error) error {
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return nil
	}
	query := pa.ListBots{MachineID: h.o.MachineID, PageSize: pa.MaxPageRows}
	for {
		page, err := st.List(ctx, query)
		if err != nil {
			return err
		}
		for _, bot := range page.Items {
			if err = visit(st, bot); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		query.Cursor = page.NextCursor
	}
}

func (h *Host) Usage() app.RuntimeUsage {
	h.mu.Lock()
	r := h.engine
	pending := h.cleanupPending
	h.mu.Unlock()
	if r == nil {
		return app.RuntimeUsage{Known: !pending}
	}
	usage := r.Usage()
	if pending {
		usage.Known = false
	}
	return usage
}

func (h *Host) runtime() (*app.Engine, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled || h.closed {
		return nil, failure(pa.Disabled, "feature")
	}
	if h.engine != nil {
		return h.engine, nil
	}
	p := &lazyProvider{factory: h.o.Provider}
	restartDB := h.o.Reader
	if restartDB == nil {
		restartDB = h.o.Database
	}
	r, err := app.NewRuntime(app.RuntimeOptions{DiscoveryCheck: h.checkDiscoveryHandoff, NetworkCheck: h.checkNetworkTurn, NativeHistory: h.o.NativeHistory, Commands: newTranscriptCommands(h.profiles), Repository: h.store, RestartHistory: featurestore.NewRestartHistoryStore(restartDB), Handoffs: featurestore.NewHandoffStore(h.store), Memory: h.store, WorkBridge: h.bridge, ProjectResolver: h.o.Projects, LeadQuotaNear: h.o.Lead.QuotaNear, Provider: &ownedProvider{h: h, p: p}, Clock: h.o.Clock, ID: h.o.ID, Limits: h.o.Limits, Rooms: h.rooms, Attachments: h.o.Attachments, Inputs: h.o.Inputs, SharedMemory: h.o.Lead.SharedMemory, ReplyLanguage: h.o.ProductLanguage, Charter: hostCharters{store: h.store, charters: charterStore(h), clock: h.o.Clock}, Authorize: func(ctx context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
		f, s, e := h.background(ctx, key, true)
		if e != nil {
			return f, s, e
		}
		_, e = h.current(ctx, key)
		return f, s, e
	}})
	if err == nil {
		h.engine = r
	}
	return r, err
}

// Recover is explicit opt-in queue recovery; only known-unsent queue entries
// may run. For history reconciliation without an Engine, use RecoverWork.
func (h *Host) Recover(ctx context.Context, key pa.BotKey) error {
	if _, _, err := h.background(ctx, key, true); err != nil {
		return err
	}
	r, err := h.runtime()
	if err != nil {
		return err
	}
	return r.Recover(ctx, key)
}

func (h *Host) RecoverWork(ctx context.Context, key pa.BotKey, taskID string, expires time.Time) (pa.WorkLink, error) {
	if _, err := h.human(ctx, key, false); err != nil {
		return pa.WorkLink{}, err
	}
	// Service's authority validation remains mandatory on this composition seam.
	s, err := h.Service()
	if err != nil {
		return pa.WorkLink{}, err
	}
	if _, _, _, err = s.Get(ctx, key); err != nil {
		return pa.WorkLink{}, err
	}
	current, err := h.current(ctx, key)
	if err != nil {
		return pa.WorkLink{}, err
	}
	h.mu.Lock()
	err = connect(h)
	a, b := h.authority, h.bridge
	h.mu.Unlock()
	if err != nil {
		return pa.WorkLink{}, err
	}
	actor, err := a.Issue(ctx, current.Fence, []pa.ActorOperation{pa.ReadWork}, expires)
	if err != nil {
		return pa.WorkLink{}, err
	}
	return b.Status(ctx, actor, taskID)
}

type runtimeFacade struct{ h *Host }

var _ app.SessionResetter = runtimeFacade{}

func (f runtimeFacade) RestartResumeTurn(ctx context.Context, head app.ReadViewHead) string {
	r, err := f.h.runtime()
	if err != nil {
		return ""
	}
	return r.RestartResumeTurn(ctx, head)
}

func (f runtimeFacade) Submit(ctx context.Context, q app.Submission) (pa.Receipt, error) {
	r, e := f.h.runtime()
	if e != nil {
		return pa.Receipt{}, e
	}
	return r.Submit(ctx, q)
}
func (f runtimeFacade) EditQueue(ctx context.Context, q app.QueueEditRequest, check func(context.Context) error) (pa.Receipt, error) {
	r, err := f.h.runtime()
	if err != nil {
		return pa.Receipt{}, err
	}
	return r.EditQueue(ctx, q, check)
}

func (f runtimeFacade) NewSession(ctx context.Context, c pa.Command, expected int64) (pa.Receipt, error) {
	r, err := f.h.runtime()
	if err != nil {
		return pa.Receipt{}, err
	}
	return r.NewSession(ctx, c, expected)
}

func (f runtimeFacade) SendNow(ctx context.Context, q app.SendNowRequest) (pa.Receipt, error) {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return pa.Receipt{}, failure(pa.StaleGeneration, "runtime")
	}
	return r.SendNow(ctx, q)
}
func (f runtimeFacade) Stop(ctx context.Context, q app.StopRequest) (pa.Receipt, error) {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return pa.Receipt{}, failure(pa.StaleGeneration, "runtime")
	}
	return r.Stop(ctx, q)
}
func (f runtimeFacade) Answer(ctx context.Context, q app.AnswerRequest) (pa.Receipt, error) {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return pa.Receipt{}, failure(pa.StaleGeneration, "runtime")
	}
	return r.Answer(ctx, q)
}
func (f runtimeFacade) Disable(ctx context.Context, p pa.ProjectSelection) error {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return nil
	}
	return r.Disable(ctx, p)
}

type routineIdleMark struct {
	frontier   int64
	botVersion int64
	nextWake   time.Time
}

type routineSweepCache struct {
	valid    bool
	frontier int64
	nextWake time.Time
	bots     []pa.Bot
}

type routineSweepRunner struct {
	db              *sql.DB
	store           *featurestore.Store
	machineID       string
	runtime         func() (*app.Engine, error)
	refreshCommands func(context.Context, []pa.Bot) error
	idleMarks       map[pa.BotKey]routineIdleMark
	sweep           routineSweepCache
}

func routineSweepReusable(sweep routineSweepCache, frontier int64, hasFrontier bool, now time.Time) bool {
	return hasFrontier && sweep.valid && sweep.frontier == frontier &&
		(sweep.nextWake.IsZero() || now.Before(sweep.nextWake))
}

// The enabled Host owns one tick and stops it before actor teardown. It never
// constructs a native provider when there are no due or pending definitions.
func (h *Host) routineTick(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(pa.MaxRoutineTickMilliseconds) * time.Millisecond)
	defer ticker.Stop()
	ticks := 0
	runner := routineSweepRunner{
		db:              h.statusReader(),
		store:           h.store,
		machineID:       h.o.MachineID,
		runtime:         h.runtime,
		refreshCommands: h.refreshCommands,
		idleMarks:       map[pa.BotKey]routineIdleMark{},
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ticks++
			watchCommands := ticks%pa.CommandWatchTicks == 0
			now := h.o.Clock()
			_ = h.expireWaitingDecisions(ctx, now)
			h.tickBackgroundTasks(ctx)
			h.mu.Lock()
			serverRegistry := h.serverRegistry
			h.mu.Unlock()
			if serverRegistry != nil {
				check, done := context.WithTimeout(ctx, h.o.Limits.CleanupTimeout)
				h.logReconcile(serverRegistry.Reconcile(check, h.serverCheck))
				done()
			}
			_ = runner.step(ctx, now, watchCommands)
		}
	}
}

func (r *routineSweepRunner) step(ctx context.Context, now time.Time, watchCommands bool) bool {
	frontier, frontierErr := featurestore.RosterFrontier(ctx, r.db, r.machineID)
	hasFrontier := frontierErr == nil
	if routineSweepReusable(r.sweep, frontier, hasFrontier, now) {
		if watchCommands {
			_ = r.refreshCommands(ctx, r.sweep.bots)
		}
		return false
	}
	seenBots := map[pa.BotKey]struct{}{}
	var allBots []pa.Bot
	var earliestWake time.Time
	recordWake := func(at time.Time) {
		if !at.IsZero() && (earliestWake.IsZero() || at.Before(earliestWake)) {
			earliestWake = at
		}
	}
	allClean := hasFrontier
	afterMachine, afterBot := "", ""
	for {
		bots, hasMore, err := featurestore.ListBotHeads(ctx, r.db, r.machineID, afterMachine, afterBot, pa.MaxPageRows)
		if err != nil {
			allClean = false
			break
		}
		if watchCommands {
			_ = r.refreshCommands(ctx, bots)
		}
		allBots = append(allBots, bots...)
		for _, b := range bots {
			seenBots[b.Key] = struct{}{}
			defs, runs, e := r.store.Routines(ctx, b.Key)
			if e != nil {
				allClean = false
				continue
			}
			needed, hasMainQueued, nextWake := routineTickNeed(defs, runs, now)
			recordWake(nextWake)
			if !needed {
				delete(r.idleMarks, b.Key)
				continue
			}
			if !hasMainQueued && hasFrontier {
				if mark, ok := r.idleMarks[b.Key]; ok &&
					mark.frontier == frontier &&
					mark.botVersion == b.Version &&
					(mark.nextWake.IsZero() || now.Before(mark.nextWake)) {
					recordWake(mark.nextWake)
					continue
				}
			}
			eng, e := r.runtime()
			if e != nil {
				allClean = false
				continue
			}
			if tickErr := eng.Routines.TickRoutines(ctx, b.Key); tickErr != nil {
				delete(r.idleMarks, b.Key)
				allClean = false
				continue
			}
			if !hasMainQueued && hasFrontier {
				if after, afterErr := featurestore.RosterFrontier(ctx, r.db, r.machineID); afterErr == nil && after == frontier {
					r.idleMarks[b.Key] = routineIdleMark{frontier: frontier, botVersion: b.Version, nextWake: nextWake}
				} else {
					delete(r.idleMarks, b.Key)
					allClean = false
				}
			} else {
				delete(r.idleMarks, b.Key)
				allClean = false
			}
		}
		if !hasMore || len(bots) == 0 {
			break
		}
		last := bots[len(bots)-1].Key
		afterMachine, afterBot = last.MachineID, last.BotID
	}
	for key := range r.idleMarks {
		if _, ok := seenBots[key]; !ok {
			delete(r.idleMarks, key)
		}
	}
	if allClean {
		if afterSweep, afterErr := featurestore.RosterFrontier(ctx, r.db, r.machineID); afterErr == nil && afterSweep == frontier {
			r.sweep = routineSweepCache{valid: true, frontier: frontier, nextWake: earliestWake, bots: allBots}
			return true
		}
	}
	r.sweep.valid = false
	return true
}

func routineTickNeed(defs []pa.Routine, runs []pa.RoutineRun, now time.Time) (needed, hasMainQueued bool, nextWake time.Time) {
	recordWake := func(at time.Time) {
		if at.IsZero() || !at.After(now) {
			return
		}
		if nextWake.IsZero() || at.Before(nextWake) {
			nextWake = at
		}
	}
	for _, d := range defs {
		if !d.Enabled || d.Deleted || d.NextDue.IsZero() {
			continue
		}
		if !now.Before(d.NextDue) {
			needed = true
		} else {
			recordWake(d.NextDue)
		}
	}
	for _, run := range runs {
		if run.State != pa.TurnQueued {
			continue
		}
		if run.TurnID != "" {
			hasMainQueued = true
		}
		if run.NotBefore.IsZero() || !run.NotBefore.After(now) {
			needed = true
		} else {
			recordWake(run.NotBefore)
		}
	}
	return needed, hasMainQueued, nextWake
}

// AgentRests reads the machine-owned default identities without starting a provider.
func (h *Host) AgentRests(ctx context.Context) ([]pa.AgentRest, error) {
	rests := []pa.AgentRest{}
	if h == nil {
		return rests, nil
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return rests, nil
	}
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex} {
		rest, err := st.AgentRest(ctx, h.o.MachineID, agent)
		if err != nil {
			return nil, err
		}
		if rest != nil {
			rests = append(rests, *rest)
		}
	}
	return rests, nil
}

func (f runtimeFacade) TeamCoordinator() *app.TeamCoordinator {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	return f.h.team
}
func (f runtimeFacade) BusyElsewhere(ctx context.Context, member, group pa.BotKey) (bool, error) {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return false, nil
	}
	return r.BusyElsewhere(ctx, member, group)
}
func (f runtimeFacade) CancelRoomTurns(ctx context.Context, group, member pa.BotKey, active bool) error {
	f.h.mu.Lock()
	r := f.h.engine
	f.h.mu.Unlock()
	if r == nil {
		return nil
	}
	return r.CancelRoomTurns(ctx, group, member, active)
}

// logReconcile writes a Reconcile failure once per distinct failure, and once
// when it clears. The codes name no command, folder or Project.
func (h *Host) logReconcile(err error) {
	text := ""
	if err != nil {
		text = string(pa.Code(err))
		if text == "" {
			text = "unclassified"
		}
	}
	h.mu.Lock()
	changed := text != h.serverReconcileLogged
	h.serverReconcileLogged = text
	h.mu.Unlock()
	if !changed {
		return
	}
	if text == "" {
		log.Printf("bots: dev server authority checks succeed again")
		return
	}
	log.Printf("bots: dev server authority check failed: %s", text)
}

// roomPictures is the picture store when it can also keep a copy, which the
// production store can; a read-only reader leaves room pictures prompt-only.
func roomPictures(o Options) app.RoomPictures {
	if p, ok := o.Attachments.(app.RoomPictures); ok {
		return p
	}
	return nil
}
