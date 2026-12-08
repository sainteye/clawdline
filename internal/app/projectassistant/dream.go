package projectassistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// DreamRepository owns dream bookmarks, kept dream runs, and atomic dream
// memory writes without bundling core Bot repository methods.
type DreamRepository interface {
	DreamMemory(context.Context, pa.BotKey) (pa.MemoryRevision, []pa.MemoryEntry, []string, error)
	DreamState(context.Context, pa.BotKey) (pa.DreamState, error)
	SaveDreamState(context.Context, pa.BotKey, pa.DreamState) error
	DreamRun(context.Context, pa.BotKey, string) (pa.DreamRun, error)
	DreamRuns(context.Context, pa.BotKey) ([]pa.DreamRun, error)
	ApplyDream(context.Context, DreamWrite) (pa.MemoryRevision, error)
}

type compositeDreamStore struct {
	Repository
	DreamRepository
}

// CombineDreamStore joins a core Repository with a dedicated DreamRepository to
// satisfy DreamStore without bundling dream persistence onto Store.
func CombineDreamStore(repo Repository, dreams DreamRepository) DreamStore {
	return compositeDreamStore{Repository: repo, DreamRepository: dreams}
}

func resolveDreamStore(opts ServiceOptions) (DreamStore, bool) {
	if opts.Dreams != nil {
		return compositeDreamStore{Repository: opts.Repository, DreamRepository: opts.Dreams}, true
	}
	st, ok := opts.Repository.(DreamStore)
	return st, ok
}

func resolveDreamRuns(opts ServiceOptions) (interface {
	DreamRuns(context.Context, pa.BotKey) ([]pa.DreamRun, error)
}, bool) {
	if opts.Dreams != nil {
		return opts.Dreams, true
	}
	dreams, ok := opts.Repository.(interface {
		DreamRuns(context.Context, pa.BotKey) ([]pa.DreamRun, error)
	})
	return dreams, ok
}

// DreamStore is what a dream reads and writes; callers compose it from a core
// Repository and a dedicated DreamRepository via CombineDreamStore.
type DreamStore interface {
	Bot(context.Context, pa.BotKey) (pa.Bot, error)
	Conversation(context.Context, pa.BotKey, string) (pa.Conversation, error)
	Turn(context.Context, pa.BotKey, string) (pa.Turn, error)
	PendingTurns(context.Context, pa.BotKey) ([]pa.Turn, error)
	Messages(context.Context, HistoryQuery) (MessagePage, error)
	DreamMemory(context.Context, pa.BotKey) (pa.MemoryRevision, []pa.MemoryEntry, []string, error)
	DreamState(context.Context, pa.BotKey) (pa.DreamState, error)
	SaveDreamState(context.Context, pa.BotKey, pa.DreamState) error
	DreamRun(context.Context, pa.BotKey, string) (pa.DreamRun, error)
	ApplyDream(context.Context, DreamWrite) (pa.MemoryRevision, error)
}

// DreamPropose runs the model on the Bot's agent with no tools and returns
// its JSON answer.
type DreamPropose func(ctx context.Context, agent pa.Agent, system, material, schema string) ([]byte, error)

type DreamOptions struct {
	Now       time.Time
	Location  *time.Location
	ID        string
	QuotaNear func(pa.Bot, time.Time) bool
	// Force skips the once-a-day, quiet and enough-messages gates; the
	// memory evaluation uses it to dream after every session.
	Force bool
}

// DreamOutcome says what a dream did, for logs and tests.
type DreamOutcome string

const (
	DreamAlreadyToday DreamOutcome = "already_today"
	DreamBusy         DreamOutcome = "busy"
	DreamQuotaNear    DreamOutcome = "quota_near"
	DreamTooFew       DreamOutcome = "too_few_messages"
	DreamUnsupported  DreamOutcome = "unsupported_agent"
	DreamNothing      DreamOutcome = "nothing_to_change"
	DreamStale        DreamOutcome = "memory_changed"
	DreamApplied      DreamOutcome = "applied"
)

// DreamBot runs one Bot's dream when its gates allow. A run that asked the
// model marks the day, so a failing model is asked at most once a day; the
// bookmark moves only past messages a finished run read.
func DreamBot(ctx context.Context, st DreamStore, propose DreamPropose, key pa.BotKey, o DreamOptions) (DreamOutcome, *pa.DreamRun, error) {
	bot, err := st.Bot(ctx, key)
	if err != nil {
		return "", nil, err
	}
	if bot.Agent != pa.ClaudeCode && bot.Agent != pa.Codex {
		return DreamUnsupported, nil, nil
	}
	loc := o.Location
	if loc == nil {
		loc = time.Local
	}
	today := o.Now.In(loc).Format(time.DateOnly)
	state, err := st.DreamState(ctx, key)
	if err != nil {
		return "", nil, err
	}
	if state.Day == today && !o.Force {
		return DreamAlreadyToday, nil, nil
	}
	conversation, err := st.Conversation(ctx, key, bot.ConversationID)
	if err != nil {
		return "", nil, err
	}
	pending, err := st.PendingTurns(ctx, key)
	if err != nil {
		return "", nil, err
	}
	if conversation.ActiveTurnID != "" || len(pending) > 0 {
		return DreamBusy, nil, nil
	}
	if o.QuotaNear != nil && o.QuotaNear(bot, o.Now) {
		return DreamQuotaNear, nil, nil
	}
	messages, through, newest, err := dreamMaterial(ctx, st, bot, state.ThroughSeq, loc)
	if err != nil {
		return "", nil, err
	}
	if !o.Force && !newest.IsZero() && o.Now.Sub(newest) < pa.DreamQuiet {
		return DreamBusy, nil, nil
	}
	substantive := 0
	for _, m := range messages {
		if m.FromPerson && pa.DreamSubstantive(m.Text) {
			substantive++
		}
	}
	if substantive < pa.DreamMinMessages && !(o.Force && substantive > 0) {
		return DreamTooFew, nil, nil
	}
	revision, live, forgotten, err := st.DreamMemory(ctx, key)
	if err != nil {
		return "", nil, err
	}
	entries := make([]pa.DreamEntry, 0, len(live))
	for _, e := range live {
		entries = append(entries, pa.DreamEntry{Entry: e, Person: protectedDreamMemory(e)})
	}
	system, material := pa.DreamPrompt(entries, messages, today)
	// The day is spent before the model answers: an agent that fails or is
	// out of quota is not asked again until tomorrow.
	if err = st.SaveDreamState(ctx, key, pa.DreamState{ThroughSeq: state.ThroughSeq, Day: today}); err != nil {
		return "", nil, err
	}
	raw, err := propose(ctx, bot.Agent, system, material, pa.DreamSchema)
	if err != nil {
		return "", nil, fmt.Errorf("dream model: %w", err)
	}
	plan, ok := pa.ParseDreamPlan(raw)
	if !ok {
		return "", nil, errors.New("dream model answered without a plan")
	}
	kept, _ := pa.AuditDream(entries, messages, forgotten, plan)
	next := pa.DreamState{ThroughSeq: through, Day: today}
	if kept.Len() == 0 {
		return DreamNothing, nil, st.SaveDreamState(ctx, key, next)
	}
	run, upserts, removes := dreamChanges(bot, revision, live, messages, kept, o.ID, o.Now, through)
	run.Revision = revision.Revision + 1
	_, err = st.ApplyDream(ctx, DreamWrite{
		Command: runtimeCommand(key, pa.MemorySaveOperation, "dream-"+o.ID, struct {
			Run     string
			Through int64
		}{o.ID, through}),
		Project: bot.Project, ExpectedRevision: revision.Revision, Upserts: upserts, Removes: removes, Run: &run, State: next,
	})
	if pa.Code(err) == pa.StaleVersion || pa.Code(err) == pa.ContextStale {
		// Memory changed while the model worked; the material waits for
		// tomorrow's run, which reads the newer memory.
		return DreamStale, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return DreamApplied, &run, nil
}

// dreamMaterial reads the chat after the bookmark, oldest first: the
// person's typed messages in their own turns, and the Bot's replies in those
// turns as context. It stops after MaxDreamMessages of the person's; through
// is the last message read, newest the time of the newest message at all.
// Approval protects a fact from automatic edits while keeping Bot authorship.
func protectedDreamMemory(entry pa.MemoryEntry) bool {
	if len(entry.Sources) == 0 {
		return false
	}
	switch entry.Sources[len(entry.Sources)-1].Kind {
	case pa.HumanMemorySource, pa.HumanCardEditSource, pa.ApprovedBotMemorySource:
		return true
	}
	return false
}

func dreamMaterial(ctx context.Context, st DreamStore, bot pa.Bot, after int64, loc *time.Location) (out []pa.DreamMessage, through int64, newest time.Time, err error) {
	var all []pa.Message
	before := int64(0)
	for {
		page, err := st.Messages(ctx, HistoryQuery{Key: bot.Key, ConversationID: bot.ConversationID, BeforeSeq: before, PageSize: pa.MaxPageRows})
		if err != nil {
			return nil, 0, time.Time{}, err
		}
		done := !page.HasMore
		for _, m := range page.Items {
			if newest.IsZero() || m.At.After(newest) {
				newest = m.At
			}
			if m.Seq <= after {
				done = true
				continue
			}
			all = append(all, m)
		}
		if done || len(page.Items) == 0 {
			break
		}
		before = page.NextBeforeSeq
	}
	through = after
	turns := map[string]bool{}
	people := 0
	clip := func(s string, n int) string {
		r := []rune(s)
		if len(r) > n {
			r = r[:n]
		}
		return string(r)
	}
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i]
		person, seen := turns[m.TurnID]
		if !seen {
			turn, err := st.Turn(ctx, bot.Key, m.TurnID)
			if err != nil && pa.Code(err) != pa.NotFound {
				return nil, 0, time.Time{}, err
			}
			person = err == nil && pa.DreamPersonTurn(turn)
			turns[m.TurnID] = person
		}
		mine := person && m.Kind == pa.UserMessage && m.DecisionReply == nil && m.Notice == nil
		if mine && people == pa.MaxDreamMessages {
			break
		}
		through = m.Seq
		date := m.At.In(loc).Format(time.DateOnly)
		switch {
		case mine:
			people++
			out = append(out, pa.DreamMessage{ID: m.ID, FromPerson: true, Text: clip(m.Text, pa.MaxDreamMessageRunes), Date: date})
		case person && m.Kind == pa.AssistantMessage && strings.TrimSpace(m.Text) != "":
			out = append(out, pa.DreamMessage{ID: m.ID, Text: clip(m.Text, pa.MaxDreamReplyRunes), Date: date})
		}
	}
	return out, through, newest, nil
}

// dreamBuild collects one run's entry writes in order, keeping each changed
// entry's first form for undo.
type dreamBuild struct {
	bot      pa.Bot
	revision pa.MemoryRevision
	messages []pa.DreamMessage
	run      pa.DreamRun
	byID     map[string]pa.MemoryEntry
	changed  map[string]pa.MemoryEntry
	order    []string
	newNotes map[string]string // title → id, so appends to one new note land together
	own      pa.MemorySource
	n        int
}

func (b *dreamBuild) fresh() string {
	b.n++
	return fmt.Sprintf("dream-%s-%d", b.run.ID, b.n)
}

// cite is the provenance of the message a change quotes.
func (b *dreamBuild) cite(label string) []pa.MemorySource {
	if m := pa.DreamCitedMessage(b.messages, label); m != "" {
		return []pa.MemorySource{{ID: m, Key: b.bot.Key, Project: b.bot.Project, Kind: "message", Revision: b.revision.Revision}}
	}
	return nil
}

// touch is the entry as this run has it so far.
func (b *dreamBuild) touch(id string) pa.MemoryEntry {
	if e, ok := b.changed[id]; ok {
		return e
	}
	e := b.byID[id]
	b.run.Before = append(b.run.Before, e)
	b.order = append(b.order, id)
	return e
}

// put records an entry's new form; the dream becomes its latest author.
func (b *dreamBuild) put(e pa.MemoryEntry, extra ...pa.MemorySource) {
	var sources []pa.MemorySource
	for _, s := range append(e.Sources, extra...) {
		if s.ID != b.own.ID {
			sources = append(sources, s)
		}
	}
	e.Sources = append(sources, b.own)
	if _, ok := b.changed[e.ID]; !ok {
		if _, existing := b.byID[e.ID]; !existing {
			b.order = append(b.order, e.ID)
		}
	}
	b.changed[e.ID] = e
}

func (b *dreamBuild) noteFor(id, title, summary string) pa.MemoryEntry {
	if id != "" {
		e := b.touch(id)
		if !slices.Contains(b.run.Notes, e.Title) {
			b.run.Notes = append(b.run.Notes, e.Title)
		}
		return e
	}
	if existing, ok := b.newNotes[title]; ok {
		return b.changed[existing]
	}
	e := pa.MemoryEntry{ID: b.fresh(), Key: b.bot.Key, Project: b.bot.Project, Kind: pa.TopicMemory, Title: title, Summary: summary}
	b.newNotes[title] = e.ID
	b.run.Created = append(b.run.Created, e.ID)
	b.run.Notes = append(b.run.Notes, title)
	return e
}

func dreamLine(body, line string) string {
	if strings.TrimSpace(body) == "" {
		return line
	}
	return body + "\n" + line
}

// rewrite gives an existing fact new text, kept with its old text for the view.
func (b *dreamBuild) rewrite(id, text string, sources ...pa.MemorySource) {
	e := b.touch(id)
	b.run.Changed = append(b.run.Changed, e.Text)
	e.Text = strings.TrimSpace(text)
	b.run.Added = append(b.run.Added, e.Text)
	b.put(e, sources...)
}

// moveOut moves facts word for word into a note and returns the facts taken out.
func (b *dreamBuild) moveOut(m pa.DreamMoveOut) []string {
	e := b.noteFor(m.Note, m.Title, m.Summary)
	var moved []pa.MemorySource
	for _, id := range m.Entries {
		fact := b.touch(id)
		e.Text = dreamLine(e.Text, fact.Text)
		moved = append(moved, fact.Sources...)
	}
	if pa.ValidateMemoryContent(e) != nil {
		return nil
	}
	for _, id := range m.Entries {
		b.run.Changed = append(b.run.Changed, b.byID[id].Text)
	}
	b.put(e, moved...)
	return m.Entries
}

// dreamChanges turns an audited plan into entries to write and remove, and
// the run record that can undo them.
func dreamChanges(bot pa.Bot, revision pa.MemoryRevision, live []pa.MemoryEntry, messages []pa.DreamMessage, plan pa.DreamPlan, id string, now time.Time, through int64) (pa.DreamRun, []pa.MemoryEntry, []string) {
	b := &dreamBuild{bot: bot, revision: revision, messages: messages, byID: map[string]pa.MemoryEntry{}, changed: map[string]pa.MemoryEntry{}, newNotes: map[string]string{},
		run: pa.DreamRun{ID: id, At: now.UTC(), ThroughSeq: through, Added: []string{}, Changed: []string{}, Notes: []string{}, Created: []string{}, Before: []pa.MemoryEntry{}},
		own: pa.MemorySource{ID: "dream:" + id, Key: bot.Key, Project: bot.Project, Kind: pa.DreamSource, Revision: revision.Revision}}
	for _, e := range live {
		b.byID[e.ID] = e
	}
	for _, a := range plan.Add {
		e := pa.MemoryEntry{ID: b.fresh(), Key: bot.Key, Project: bot.Project, Text: strings.TrimSpace(a.Text)}
		b.run.Created = append(b.run.Created, e.ID)
		b.run.Added = append(b.run.Added, e.Text)
		b.put(e, b.cite(a.Message)...)
	}
	for _, u := range plan.Update {
		b.rewrite(u.Entry, u.Text, b.cite(u.Message)...)
	}
	for _, r := range plan.Review {
		b.rewrite(r.Entry, r.Text)
	}
	for _, a := range plan.Append {
		e := b.noteFor(a.Note, a.Title, a.Summary)
		e.Text = dreamLine(e.Text, strings.TrimSpace(a.Text))
		if pa.ValidateMemoryContent(e) == nil {
			b.put(e, b.cite(a.Message)...) // a full note leaves the line for a note of its own
		}
	}
	var removes []string
	for _, m := range plan.MoveOut {
		removes = append(removes, b.moveOut(m)...)
	}
	var upserts []pa.MemoryEntry
	for _, entryID := range b.order {
		if e, ok := b.changed[entryID]; ok && !slices.Contains(removes, entryID) {
			e.Revision = revision.Revision
			upserts = append(upserts, e)
		}
	}
	return b.run, upserts, removes
}

// UndoDream puts back what a kept run changed and takes out what it added,
// unless something the run touched was changed again after it: then the
// person's or Bot's later write wins and the undo is refused.
func UndoDream(ctx context.Context, st DreamStore, cmd pa.Command, id string) (pa.MemoryRevision, error) {
	key := cmd.Key
	run, err := st.DreamRun(ctx, key, id)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	if run.Undone {
		return pa.MemoryRevision{}, &pa.Failure{Code: pa.StaleVersion, Field: "dream_undone"}
	}
	bot, err := st.Bot(ctx, key)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	revision, live, _, err := st.DreamMemory(ctx, key)
	if err != nil {
		return pa.MemoryRevision{}, err
	}
	byID := map[string]pa.MemoryEntry{}
	for _, e := range live {
		byID[e.ID] = e
	}
	later := func(entryID string) bool { e, ok := byID[entryID]; return ok && e.Revision > run.Revision }
	var removes []string
	for _, entryID := range run.Created {
		if later(entryID) {
			return pa.MemoryRevision{}, &pa.Failure{Code: pa.ContextStale, Field: "dream_undo"}
		}
		if _, ok := byID[entryID]; ok {
			removes = append(removes, entryID)
		}
	}
	upserts := make([]pa.MemoryEntry, 0, len(run.Before))
	for _, e := range run.Before {
		if later(e.ID) {
			return pa.MemoryRevision{}, &pa.Failure{Code: pa.ContextStale, Field: "dream_undo"}
		}
		e.Revision = revision.Revision
		upserts = append(upserts, e)
	}
	return st.ApplyDream(ctx, DreamWrite{
		Command: cmd, Project: bot.Project, ExpectedRevision: revision.Revision, Upserts: upserts, Removes: removes, Undo: id,
	})
}

// DreamHistory is the Dreams view of kept runs: what each added, the former
// text it changed or moved into a note, and the notes it wrote.
func DreamHistory(runs []pa.DreamRun) *pa.MemoryDreamHistory {
	out := &pa.MemoryDreamHistory{Runs: []pa.MemoryDreamRun{}}
	for _, r := range runs {
		out.Runs = append(out.Runs, pa.MemoryDreamRun{ID: r.ID, At: r.At.UTC().Format(time.RFC3339), Added: r.Added, Archived: r.Changed, Notes: r.Notes, Undone: r.Undone})
	}
	return out
}
