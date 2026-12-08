// Package app composes the ports into the readings and commands the transports
// expose. It depends on the domain and on the port interfaces, never on a
// platform implementation.
package app

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type Inventory struct {
	// SquadRole resolves a process's immutable launch ID against its terminal.
	// It is optional for inventories without a durable role store.
	SquadRole func(context.Context, session.Session) string
	// DiscoverExternal defaults to true; false keeps external terminal presence only.
	DiscoverExternal func() bool
	Process          ports.ProcessHost
	Terminals        []ports.TerminalHost
	Identity         ports.IdentityHost
	Agents           ports.AgentHost
	// Screen is one capture, now, on the caller's own clock. It is what
	// answers a menu (Actions.Key) and what the broker reads before it types a
	// briefing into a child — both of which act on what is drawn now, and a
	// screen from eight seconds ago is not that.
	Screen ports.ScreenHost
	// Held is what the list reads instead: a screen kept and refreshed behind
	// the answer, bounded in how many captures it may have in flight and left
	// alone after a failure (screen_held.go). Nil falls back to Screen, which
	// is what a hand-built Inventory in a test wants.
	Held *HeldScreens
	// Activity is the bound on how many rows one reading may ask an activity
	// time of, and the record of what the last one spent
	// (activity_reads.go). Nil is the register's default with nothing
	// measured, which is what a hand-built Inventory in a test wants.
	Activity *ActivityReads
}

// screens is the reader the list uses: the held one where there is one.
func (in Inventory) screens() ports.ScreenHost {
	if in.Held != nil {
		return in.Held
	}
	return in.Screen
}

// Read takes one reading of the machine from every source and merges them.
//
// An assistant running inside a tmux pane is seen twice: once by the process
// table, which knows it is running, and once by tmux, which also knows its
// pane id, title and working directory. The tmux row wins on the merge because
// it carries more, and the two are recognised as one session by their tty.
//
// Completeness is the AND of its sources: one unreadable source makes the whole
// reading non-authoritative, because what it casts doubt on is whether the list
// is complete at all — not one row in it. Each source's own answer is kept
// beside the AND (Sources), because "is this tmux pane gone" is a question
// only tmux can answer, and the AND would let an iTerm2 that cannot be asked
// veto it for ever — or, read the other way, let a reading with iTerm2 rows
// in it stand in for a tmux listing that failed.
//
// The named regions a source could not read (session.Gap) are merged with the
// same rule and for the same reason one rung further down: a source that is
// incomplete because of one window it cannot open has told a reader something
// much narrower than "this source is unreliable", and Inventory.ProvesAbsence
// is where the narrower thing is read.
func (in Inventory) Read(ctx context.Context) session.Inventory {
	merged := session.Inventory{
		ObservedAt: time.Now(),
		Provenance: "merged",
		Complete:   true,
		Sources:    map[string]bool{},
	}

	if in.DiscoverExternal != nil && !in.DiscoverExternal() {
		in = in.managedOnly(ctx)
	}
	// The identity source is refreshed here rather than by whoever calls this.
	// It used to be the caller's job, and of the six places that read an
	// inventory only two remembered — so the board, the coordinator, the
	// session actions and the usage report were all reading identities from an
	// earlier moment, which shows up as sessions that have no conversation id
	// and therefore no record to read. A precondition that every caller must
	// remember is a precondition that will be forgotten.
	if h, ok := in.Identity.(interface{ Refresh() }); ok {
		h.Refresh()
	}

	byTTY := map[string]session.Session{}
	order := []string{}

	add := func(src session.Inventory) {
		// A source turned off answered nothing: it makes the reading
		// incomplete — the list is not all there is — and is recorded by
		// name, but it is not a source answer to retain or expire (D55) and
		// it lists no rows.
		if src.Disabled != "" {
			merged.Complete = false
			if merged.DisabledSources == nil {
				merged.DisabledSources = map[string]string{}
			}
			merged.DisabledSources[src.Provenance] = src.Disabled
			merged.Notes = append(merged.Notes, src.Notes...)
			return
		}
		if !src.Complete {
			merged.Complete = false
		}
		// Two sources with one name are one source: either failing makes it
		// incomplete.
		if prev, seen := merged.Sources[src.Provenance]; seen {
			merged.Sources[src.Provenance] = prev && src.Complete
		} else {
			merged.Sources[src.Provenance] = src.Complete
		}
		merged.Notes = append(merged.Notes, src.Notes...)
		// A gap keeps its own source's name, so a merged reading can still
		// say which part of which source was not read — which is the whole
		// point of carrying it rather than a single flag.
		merged.Gaps = append(merged.Gaps, src.Gaps...)
		for _, s := range src.Sessions {
			key := s.TTY
			if key == "" {
				key = s.ID
			}
			existing, seen := byTTY[key]
			if !seen {
				order = append(order, key)
				byTTY[key] = s
				continue
			}
			byTTY[key] = richer(existing, s)
		}
	}

	// The sources are asked at once and merged in the order they were always
	// merged in — the process table, then each terminal as listed — so the
	// merge, and which row wins it, is what it was when they were asked one
	// after another. Asked in turn, the process table and tmux waited behind
	// iTerm2's list Apple Event, which may take its whole ten seconds; asked
	// together, the reading takes as long as its slowest source and no longer.
	// Each source's answer is still told to the reading as it arrives
	// (InventoryReading.Fast), because the merge below waits for the slowest
	// and a drawing in the meantime must not blame the ones that answered.
	asks := make([]func() session.Inventory, 0, len(in.Terminals)+1)
	if in.Process != nil {
		asks = append(asks, func() session.Inventory {
			inv, _ := in.Process.Scan(ctx)
			return inv
		})
	}
	for _, t := range in.Terminals {
		asks = append(asks, func() session.Inventory {
			inv, _ := t.Inventory(ctx)
			return inv
		})
	}
	answers := make([]session.Inventory, len(asks))
	var wg sync.WaitGroup
	for n, ask := range asks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[n] = ask()
			noteSourceAnswer(ctx, answers[n])
		}()
	}
	wg.Wait()
	for _, inv := range answers {
		add(inv)
	}

	sort.Strings(order)
	// An identity source may need to see every row before naming any one of
	// them: a terminal title shared by two rows names neither (Codex's bare
	// `<dir> (codex)`). The rows are handed over once, as merged and before
	// enrichment, so the source counts what the terminals reported. What it
	// counts comes back in the context this reading then asks with, because
	// other readings share the source and must not see — or clear — it.
	if h, ok := in.Identity.(interface {
		ObserveRows(context.Context, []session.Session) context.Context
	}); ok {
		rows := make([]session.Session, 0, len(order))
		for _, key := range order {
			rows = append(rows, byTTY[key])
		}
		ctx = h.ObserveRows(ctx, rows)
	}
	// One budget for the whole reading, so the bound is on what looking at
	// this machine costs and not on what one row does.
	budget := in.Activity.budget()
	var read, unread int64
	if h, ok := in.Agents.(interface{ Begin() }); ok {
		h.Begin()
	}
	for _, key := range order {
		if byTTY[key].DiscoveryExcluded {
			merged.Sessions = append(merged.Sessions, byTTY[key])
			continue
		}
		if row := byTTY[key]; row.Backend == session.BackendOwned && row.Binding == session.BindingProtocol && row.Evidence == session.EvidenceStructured {
			merged.Sessions = append(merged.Sessions, row)
			continue
		}
		row := in.enrich(ctx, byTTY[key])
		if row.IsAssistant() && row.SquadLaunchID != "" && in.SquadRole != nil {
			row.Persona = in.SquadRole(ctx, row)
		}
		if in.Agents != nil {
			row = in.Agents.ForSession(row)
		}
		row = in.readScreen(ctx, row)
		row = in.readShells(ctx, row)
		row = in.readActivity(ctx, row, &budget, &read, &unread)
		merged.Sessions = append(merged.Sessions, row)
	}
	in.Activity.spent(read, unread)
	// The terminal remains the controllable representation when someone resumes
	// the same local conversation while its old remote worker is still alive.
	terminalConversations := map[string]bool{}
	for _, row := range merged.Sessions {
		if row.Backend != session.BackendClaudeRemote && row.Assistant == session.AssistantClaude && row.ConversationID != "" {
			terminalConversations[row.ConversationID] = true
		}
	}
	rows := merged.Sessions[:0]
	for _, row := range merged.Sessions {
		if row.Backend != session.BackendClaudeRemote || !terminalConversations[row.ConversationID] {
			rows = append(rows, row)
		}
	}
	merged.Sessions = rows
	return merged
}

// readActivity asks when this session last moved (session.Activity).
//
// The answer comes from the identity source when it can give one, because the
// file that answers is the assistant's own record and that source is the one
// that knows where it is. A source that cannot say, and a row past this
// reading's budget, both get a named nothing rather than a time — which is the
// difference between a row a reader is shown and a row a failure buried.
func (in Inventory) readActivity(ctx context.Context, s session.Session, budget, read, unread *int64) session.Session {
	if !s.IsAssistant() {
		return s
	}
	h, ok := in.Identity.(interface {
		LastActivity(context.Context, session.Session) session.Activity
	})
	if !ok {
		s.Activity = session.Activity{
			Reason: session.ActivityUnsupported,
			Detail: "this daemon's identity source keeps no activity times",
		}
		return s
	}
	if *budget <= 0 {
		*unread++
		s.Activity = session.Activity{
			Reason: session.ActivityUnread,
			Detail: "this reading had already read as many records as it may (sessions.activity_reads)",
		}
		return s
	}
	*budget--
	*read++
	s.Activity = h.LastActivity(ctx, s)
	return s
}

// enrich asks the assistant's own records about a row the machine reported.
//
// What comes back outranks the process reading, and the row says so: a status
// the assistant wrote about itself is not the same kind of fact as a process
// that merely exists, and a reader has to be able to tell them apart.
//
// An assistant's name comes from the identity source alone. What a terminal
// reported as the row's title — a pane title, a tab name — is dropped here,
// because the Swift app names no session from one: a title is a place a name
// is displayed, anything in the terminal can overwrite it, and a tab renamed
// to `Default` must not rename the row. With no identity there is no name,
// and the console says where the session is instead.
func (in Inventory) enrich(ctx context.Context, s session.Session) session.Session {
	if !s.IsAssistant() {
		return s
	}
	// The terminal title is never a name by itself. It is still useful as a
	// join key for an identity source that can validate it against a provider's
	// live record (Codex's managed app-server path), so offer the raw reading to
	// the source before clearing it from the row we publish.
	terminalLabel := s.Label
	s.Label = ""
	if in.Identity == nil {
		return s
	}
	probe := s
	probe.Label = terminalLabel
	id, ok := in.Identity.ForSession(ctx, probe)
	// How the row was named — or which kind of nothing kept it nameless — is
	// an answer whether or not there was an identity behind it, so it is taken
	// before `ok` is looked at. An empty one leaves what the scan already
	// found: for Codex the scan is the source, and this must not overwrite its
	// answer with silence.
	if id.Binding != "" {
		s.Binding = id.Binding
	}
	if !ok {
		return in.named(s)
	}
	if id.ConversationID != "" {
		s.ConversationID = id.ConversationID
	}
	s.Label = id.Label
	s.Rungs = id.Rungs
	s.CustomTitle = id.CustomTitle
	if s.CWD == "" && id.CWD != "" {
		s.CWD = id.CWD
	}
	if id.Pane != "" && !session.IsTerminalPane(s.ID) && s.Backend != session.BackendClaudeRemote {
		s.ID = id.Pane
		s.Backend = session.BackendTmux
	}
	if id.Status != "" {
		if st := session.StateFromAssistantStatus(id.Status); st != session.StateUnknown || s.ExecutionMode == "" {
			s.State = st
			s.Evidence = session.EvidenceRegistry
		}
	}
	return in.named(s)
}

// named gives a row the bottom rung of its name: where the session is.
//
// It is filled here rather than by an identity source because it is the one
// rung no source can supply — it is not something an assistant knows about
// itself. Every rung above it still wins, including the two the console fills
// from the Swift store afterwards, so a task title is never displaced by this.
//
// What it replaces is a row whose label is empty. A fresh Codex has no name
// anywhere on disk until somebody types into it, and an unnamed row in a list
// of sessions reads as a session that is not there — which is exactly the row
// somebody opened a moment ago and is looking for.
func (in Inventory) named(s session.Session) session.Session {
	if !s.IsAssistant() {
		return s
	}
	if s.Rungs.Coordinate == "" {
		s.Rungs.Coordinate = session.Coordinate(s)
	}
	s.Label = session.PreferredLabel(s.Rungs)
	return s
}

// readScreen is the fallback for an assistant that keeps no live record of
// itself. It runs only where nothing better answered, so a session that told us
// what it is doing is never overruled by a guess about its screen.
//
// The live line is a different question and is read either way. A session's
// own record can say it is working; only the screen says what it is working
// on, and the Swift app draws that line under every working row whatever told
// it the state. So a registry-backed session is captured too — but only while
// it is working, which is the only time there is a line to find, or waiting
// or idle, when there may be a menu to find.
//
// **A menu beats a spinner, and beats a registry that says busy.** Claude Code
// draws its dialog below whatever came before it without always erasing the
// spinner line, and the registry can be a beat behind a dialog just drawn; of
// the two ways to be wrong for that beat, only "a waiting session shown as
// working" hides the row somebody has to act on (SessionState.read,
// SessionRegistry.merge). A registry that says waiting opens the parsing gate
// for AskUserQuestion's flush-left caret; nothing else here does, because this
// daemon installs no hooks.
//
// **A registry that says idle is read for a menu too, and only for one.**
// Claude Code puts dialogs of its own over the composer — "Teach auto mode
// about your environment?" with Yes / Not now / Don't show again, captured on
// 2026-09-26 — without its registry leaving idle. Skipped, the row read idle
// with no buttons, and every line sent from the phone was pasted into the
// dialog, never reached the input line, and came back send_unsubmitted: three
// in two minutes to one pane, and nothing on the phone could dismiss it. The
// gate stays shut for it. Its idle is not generally overruled by ReadState;
// the one stronger screen fact is a current live line, handled after the menu
// check so a dialog still wins.
func (in Inventory) readScreen(ctx context.Context, s session.Session) session.Session {
	// A tty id seen only by ps is not an iTerm2 session id. Asking iTerm2
	// to capture it can only fail, and repeated failures can stall that
	// source for sessions which really are in iTerm2. Non-interactive CLI runs
	// (`codex review`, `codex exec`, `claude -p`) have no interactive TUI
	// composer or dialog to parse either.
	if session.SourceForID(s.ID) == "ps" || s.ExecutionMode != "" {
		return s
	}
	reader := in.screens()
	if reader == nil || !s.IsAssistant() {
		return s
	}
	registry := s.Evidence == session.EvidenceRegistry
	// A registry word this build does not know has told us nothing, so it is
	// not a record that the screen would overrule: the screen still answers,
	// and only when it holds positive evidence (session.ReadState).
	unread := registry && s.State == session.StateUnknown
	screen, ok := reader.Capture(ctx, s)
	if !ok {
		s.Screen = session.ScreenUnavailable
		return in.transcriptMenu(ctx, s)
	}
	s.Screen = session.ScreenRead
	// A caret with no composer under it is a dialog whatever the registry
	// says, and one drawn before the session has a registry entry at all —
	// Claude Code's workspace-trust and bypass-permissions warnings — has no
	// other witness. Its rows are unnumbered, so without this the row read
	// as starting and drew no buttons, and a child left at such a dialog for
	// a person to answer (orchestrator dialog.go) could not be answered from
	// the console.
	gate := (registry && s.State == session.StateWaiting) || brokerstate.Choosing(screen, s.Assistant)
	if menu, found := session.ReadMenu(screen, s.Assistant, gate); found {
		if s.State != session.StateWaiting {
			s.State = session.StateWaiting
			s.Evidence = session.EvidenceScreen
		}
		menu = in.refillMenu(ctx, s, menu)
		s.Menu = &menu
		// The Swift page's transcript revision watches `line`, and a waiting
		// row never draws it, so it carries the menu's revision instead.
		s.Line = session.MenuRevision(menu)
		return s
	}
	if !registry || unread {
		if state, read := session.ReadState(screen, s.Assistant); read {
			s.State = state
			s.Evidence = session.EvidenceScreen
		}
	}
	// Codex keeps its composer usable while a background terminal runs. Its
	// registry can therefore say idle while the screen's current status line
	// says "Waiting for background terminal (…)". That live, clocked line is
	// newer evidence than the registry word and is what the Session reader
	// needs in order to know the check is still going. Menus returned above,
	// so this cannot cover a question somebody needs to answer.
	line := session.WorkingLine(screen, s.Assistant, 25)
	if registry && s.State == session.StateIdle && line != "" {
		s.State = session.StateWorking
		s.Evidence = session.EvidenceScreen
	}
	if s.State == session.StateWorking {
		s.Line = line
	}
	return s
}

// transcriptMenu is the menu of a waiting row whose screen could not be read
// this time, put together from the AskUserQuestion call its transcript says
// is still open (session.MenuFromTranscript).
//
// On 2026-10-02 four Codex tabs opened at once left iTerm2 answering no Apple
// Event for two minutes (`osascript failed: signal: killed`, the capture
// slots full); a Claude session stopped on a question in that window was
// shown as waiting with no buttons, though the parser read the same screen
// whole once it could be captured. Only the registry's waiting opens this, as
// it opens the flush-left caret: a transcript whose last entry is a question
// is not by itself somebody being asked.
func (in Inventory) transcriptMenu(ctx context.Context, s session.Session) session.Session {
	if s.Evidence != session.EvidenceRegistry || s.State != session.StateWaiting {
		return s
	}
	h, ok := in.Identity.(interface {
		OpenQuestions(context.Context, session.Session) ([]session.AskedQuestion, bool)
	})
	if !ok {
		return s
	}
	asked, ok := h.OpenQuestions(ctx, s)
	if !ok {
		return s
	}
	menu, ok := session.MenuFromTranscript(asked)
	if !ok {
		return s
	}
	s.Menu = &menu
	s.Line = session.MenuRevision(menu)
	return s
}

// refillMenu gives a menu the words the screen had no room for, from the
// questions the session's own transcript says are open — and only from the one
// the screen proves it is showing (session.RefillMenu).
func (in Inventory) refillMenu(ctx context.Context, s session.Session, menu session.Menu) session.Menu {
	h, ok := in.Identity.(interface {
		OpenQuestions(context.Context, session.Session) ([]session.AskedQuestion, bool)
	})
	if !ok || len(menu.Options) == 0 {
		return menu
	}
	asked, ok := h.OpenQuestions(ctx, s)
	if !ok {
		return menu
	}
	return session.RefillMenu(menu, asked)
}

// readShells asks what the session left running in the background, when the
// identity source can say. It is asked of every assistant row whatever its
// state: an idle row with a build still going is the one this exists for.
func (in Inventory) readShells(ctx context.Context, s session.Session) session.Session {
	h, ok := in.Identity.(interface {
		Shells(context.Context, session.Session) []session.Shell
	})
	if !ok || !s.IsAssistant() {
		return s
	}
	s.Shells = h.Shells(ctx, s)
	return s
}

// richer keeps the row that carries more, field by field, rather than letting
// whichever source answered last overwrite what another source proved.
func richer(a, b session.Session) session.Session {
	out := a
	if out.CWD == "" {
		out.CWD = b.CWD
	}
	if out.Label == "" {
		out.Label = b.Label
	}
	if out.PID == 0 {
		out.PID = b.PID
	}
	if out.Assistant == "" {
		out.Assistant = b.Assistant
	}
	if out.ExecutionMode == "" {
		out.ExecutionMode = b.ExecutionMode
	}
	if out.ExecutionMode != "" && out.State == session.StateUnknown && b.State == session.StateWorking {
		out.State = b.State
		out.Evidence = b.Evidence
	}
	// Only the process row reads a command line, so whichever side of the
	// merge it arrives on, its persona is kept.
	if out.Persona == "" {
		out.Persona = b.Persona
	}
	if out.SquadLaunchID == "" {
		out.SquadLaunchID = b.SquadLaunchID
	}
	if out.WorkflowLaunchID == "" {
		out.WorkflowLaunchID = b.WorkflowLaunchID
	}
	// Codex background threads are learned from the process row's open files.
	// A terminal row normally wins the identity merge, but it must not erase
	// that stronger, already-scoped reading.
	if len(out.Agents) == 0 && len(b.Agents) > 0 {
		out.Agents = b.Agents
	}
	if out.AgentReading.State == "" && b.AgentReading.State != "" {
		out.AgentReading = b.AgentReading
	}
	// A pane id survives a restart in a way a tty does not, so it is the better
	// identity when both are present.
	if b.Backend == session.BackendTmux {
		out.ID = b.ID
		out.Backend = b.Backend
	}
	// So is an iTerm2 session id, and it is the one the Swift app lists, the
	// one a start answers with, and the one the iTerm2 adapter finds a tab by.
	// Keeping the tty here listed every iTerm2 tab under a name no action
	// could reach. A tmux pane already on the row keeps its id: under
	// `tmux -CC` the iTerm2 mirror has no tty and never reaches this merge.
	if b.Backend == session.BackendITerm && b.ID != "" && b.ID != b.TTY && out.Backend != session.BackendTmux {
		out.ID = b.ID
		out.Backend = b.Backend
	}
	return out
}
