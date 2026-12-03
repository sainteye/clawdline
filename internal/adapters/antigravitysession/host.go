package antigravitysession

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravityacp"
	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Options selects an already signed-in personal profile. No profile is copied,
// discovered, or enabled by default. The lifetime belongs to the daemon.
type Options struct {
	// Assistant is an explicit native provider; empty keeps Gemini compatibility.
	Assistant              session.Assistant
	Executable, AccountDir string
	StateDir               string
	Args                   []string
	// NewSessionMode applies only to newly created conversations, never resume.
	NewSessionMode string
	// RawTrace explicitly opts into local raw ACP diagnostics, never Cloud export.
	RawTrace bool
	// TurnComplete runs outside conversation locks after a successful model turn.
	// It shares the host lifetime and job; callers must not create a work queue.
	TurnComplete func(context.Context, session.Session)
	// PromptAccepted runs outside conversation locks immediately after a user prompt is accepted.
	// It shares the host lifetime and job; callers must not create a work queue.
	PromptAccepted func(context.Context, session.Session)
	// OnQuota runs outside conversation locks after an explicit /usage or /quota
	// metadata read settles, allowing the daemon's shared quota service to publish
	// the same reading across the footer and every Gemini Session.
	OnQuota func(*contract.SessionLimits, error)
	// InactivityTimeout sets how long a session can remain in StateWorking without receiving
	// any session/update or permission offer before the watchdog cancels the turn and settles to idle.
	// Open tools and permission offers pause the watchdog.
	// Defaults to DefaultInactivityTimeout if <= 0.
	InactivityTimeout time.Duration
	// TurnEndGrace overrides DefaultTurnEndGrace when positive.
	TurnEndGrace time.Duration
}

// DefaultInactivityTimeout is how long a turn with no active tool and no
// permission offer may stay silent. Across 907 intervals of this machine's
// ACP trace on 2026-11-07, a turn that went on to continue was never silent
// for more than 23 seconds with no tool running; seven turns that the runtime
// never answered sat silent for 8 to 45 minutes until the person pressed Stop
// or the daemon restarted. Running tools pause it, so long commands are not
// bounded by it.
const DefaultInactivityTimeout = 3 * time.Minute

type Host struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	opts   Options
	rows   map[string]*conversation
	// offer is the account's most recent model and effort offer from any
	// conversation. A Session that has not reported its own since it was last
	// connected shows this one; a switch still reconnects and is validated live.
	offer    *knownConfig
	offerAt  time.Time
	opening  bool
	closed   bool
	jobs     sync.WaitGroup
	store    *historyStore
	trace    *wireRecorder
	traceErr string
	// continuing is set while ContinueInterrupted's sends are running.
	continuing atomic.Bool
}

type conversation struct {
	mu           sync.Mutex
	client       *antigravityprocess.Client
	row          session.Session
	entries      []contract.TranscriptEntry
	tools        map[string]int
	revision     uint64
	omitted      int
	bytes        int
	busy         bool
	stopping     bool
	opCancel     context.CancelFunc
	opDone       chan struct{}
	textIndex    int
	promptTurn   promptTurn
	writeGate    chan struct{}
	lastActivity atomic.Int64
	timedOut     atomic.Bool
	// endMarked says the model ended its latest message with TurnEndMarker.
	// replyEnded says the latest live step was assistant text closed by a
	// usage_update, with nothing after it. endedFinished says the watchdog
	// ended the turn for either reason, as a finished reply, not an error.
	endMarked        bool
	replyEnded       bool
	lastKind         string
	endedFinished    atomic.Bool
	activeTools      map[string]string // active tool ID -> native kind
	activeToolBytes  int
	model            string
	models           []contract.SessionModel
	effort           string
	efforts          []string
	structuredConfig bool
	// effortID is the native configOption that carries reasoning effort:
	// thinking_level up to AGY 1.5.0, thought_level in AGY 1.5.5.
	effortID string
	// chosenModel and chosenEffort are the person's acknowledged selections.
	// AGY 1.5 restores its defaults on load, so resume applies them again.
	chosenModel       string
	chosenEffort      string
	quota             *contract.SessionLimits
	contextKnown      bool
	context           antigravityacp.ContextUsage
	store             *historyStore
	profile           string
	generation        string
	ordinal           int64
	textOrdinal       int64
	textRole          string
	uncertain         bool
	hidden            bool
	staging           bool
	replaying         bool
	storeErr          error
	permission        *antigravityprocess.PermissionRequest
	launchContext     LaunchContext
	injected          *injectedTurn
	replaySawUser     bool
	noticeReads       map[string]bool
	autoNameAttempted bool
	// interrupted says the daemon stopped while this conversation's turn was
	// still running. ContinueInterrupted wakes it once after the next start.
	interrupted bool
	// queued holds messages sent while a turn ran, oldest first, saved with
	// the row. draining is set while one of them is being sent.
	queued []string
	// queuedPictures holds each queued message's picture paths, aligned
	// with queued; nil for a message without pictures.
	queuedPictures [][]string
	draining       bool
	// watch follows the native log after a turn ended with tools running;
	// nativeTurn says Gemini is running a turn it started itself.
	watch      *nativeWatch
	nativeTurn bool
	// listed is the background-task list its Grok process last sent (grok_tasks.go).
	listed *taskList
}

func (c *conversation) touchActivity() {
	c.lastActivity.Store(time.Now().UnixNano())
}

type Error struct {
	Code     string
	Delivery antigravityprocess.Delivery
}

func (e *Error) BeforeWrite() bool { return e.Delivery == antigravityprocess.NotWritten }

// BusyBeforeWrite distinguishes temporary admission from an uncertain effect.
func (e *Error) BusyBeforeWrite() bool { return e.Code == "busy" && e.BeforeWrite() }

// PicturesTooLarge says these pictures cannot fit one native prompt together.
func (e *Error) PicturesTooLarge() bool { return e.Code == "pictures_too_large" }
func (e *Error) Error() string          { return "antigravity_session_" + e.Code }
func refusal(code string) error         { return &Error{Code: code, Delivery: antigravityprocess.NotWritten} }

func New(ctx context.Context, opts Options) (*Host, error) {
	if (opts.Assistant != "" && opts.Assistant != session.AssistantAntigravity && opts.Assistant != session.AssistantGrok) || ctx == nil || ctx.Err() != nil || !filepath.IsAbs(opts.Executable) || !filepath.IsAbs(opts.AccountDir) {
		return nil, refusal("invalid_configuration")
	}
	if opts.InactivityTimeout <= 0 {
		if env := os.Getenv("CLAWDLINE_ACP_INACTIVITY_TIMEOUT"); env != "" {
			if d, err := time.ParseDuration(env); err == nil && d > 0 {
				opts.InactivityTimeout = d
			}
		}
	}
	if opts.InactivityTimeout <= 0 {
		opts.InactivityTimeout = DefaultInactivityTimeout
	}
	life, cancel := context.WithCancel(ctx)
	h := &Host{ctx: life, cancel: cancel, opts: opts, rows: map[string]*conversation{}}
	if opts.StateDir != "" {
		var err error
		h.store, err = openHistory(opts.StateDir)
		if err != nil {
			cancel()
			return nil, err
		}
		h.rows, err = h.store.restore(filepath.Clean(opts.AccountDir))
		if err != nil {
			h.store.db.Close()
			cancel()
			return nil, err
		}
		for _, c := range h.rows {
			h.noteOffer(c.knownConfig(), c.row.Activity.At)
		}
	}
	for _, c := range h.rows {
		if c.row.Assistant != h.assistant() {
			h.store.db.Close()
			cancel()
			return nil, refusal("identity_changed")
		}
	}
	if opts.RawTrace {
		if h.store == nil {
			h.traceErr = "trace_unavailable"
		} else if recorder, err := openWireRecorder(opts.StateDir); err != nil {
			h.traceErr = "trace_unavailable"
		} else {
			h.trace = recorder
		}
	}
	return h, nil
}
func (h *Host) assistant() session.Assistant {
	if h.opts.Assistant == session.AssistantGrok {
		return session.AssistantGrok
	}
	return session.AssistantAntigravity
}

func (h *Host) Name() string { return string(session.BackendOwned) }

func (h *Host) Open(ctx context.Context, req ports.OpenRequest) (session.Session, error) {
	return h.OpenWithContext(ctx, req, LaunchContext{})
}

func (h *Host) OpenWithContext(ctx context.Context, req ports.OpenRequest, launch LaunchContext) (session.Session, error) {
	return h.OpenWithModel(ctx, req, launch, "")
}

// OpenWithModel selects an offered native model before publishing ownership.
// No prompt is sent, and a failed ACK closes only this new private process.
func (h *Host) OpenWithModel(ctx context.Context, req ports.OpenRequest, launch LaunchContext, model string) (session.Session, error) {
	if err := launch.validate(); err != nil {
		return session.Session{}, err
	}
	if !filepath.IsAbs(req.Cwd) || req.Command != "" || len(req.Env) != 0 {
		return session.Session{}, refusal("unsupported_launch")
	}
	req.Cwd = filepath.Clean(req.Cwd)
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil || h.opening {
		h.mu.Unlock()
		return session.Session{}, refusal("unavailable")
	}
	h.opening = true
	h.jobs.Add(1)
	h.mu.Unlock()
	defer h.jobs.Done()
	defer func() { h.mu.Lock(); h.opening = false; h.mu.Unlock() }()
	c := &conversation{tools: map[string]int{}, textIndex: -1, store: h.store, profile: filepath.Clean(h.opts.AccountDir), generation: rand.Text(), launchContext: launch, listed: &taskList{}}
	ownedID := "owned:acp:" + rand.Text()
	identityPath := h.identityPath(ownedID)
	client, err := antigravityprocess.Start(h.ctx, antigravityprocess.Options{Assistant: h.assistant(), OnWire: h.wireObserver(ownedID), SessionIdentityPath: identityPath, Executable: h.opts.Executable, Args: h.processArgs(launch), AccountDir: h.opts.AccountDir, WorkingDir: req.Cwd, SquadCapabilityPath: launch.SquadCapabilityPath, MaxFrameBytes: MaxFrameBytes, CallTimeout: MaxCallTime, OnUpdate: c.update, OnPermission: c.requestPermission, OnBackgroundTasks: c.listed.set})
	if err != nil {
		return session.Session{}, err
	}
	c.mu.Lock()
	c.client = client
	c.mu.Unlock()
	keep := false
	historySaved := false
	defer func() {
		if !keep {
			_ = client.Close()
			if !historySaved && identityPath != "" {
				_ = os.Remove(identityPath)
			}
		}
	}()
	if _, err = client.Initialize(ctx); err != nil {
		return session.Session{}, err
	}
	if _, err = client.AuthenticatePersonal(ctx); err != nil {
		return session.Session{}, err
	}
	created, err := client.NewSession(ctx)
	if err != nil {
		return session.Session{}, err
	}
	if err := selectInitialMode(ctx, client, created, h.opts.NewSessionMode); err != nil {
		return session.Session{}, err
	}
	c.mu.Lock()
	err = c.readMetadata(created, true)
	c.mu.Unlock()
	if err != nil {
		return session.Session{}, err
	}
	if err := selectInitialModel(ctx, client, c, model); err != nil {
		return session.Session{}, err
	}
	if err := publishIdentityFor(identityPath, client.SessionID(), string(h.assistant())); err != nil {
		return session.Session{}, err
	}
	now := time.Now()
	c.mu.Lock()
	c.row = session.Session{ID: ownedID, Persona: launch.Persona, SquadLaunchID: launch.SquadLaunchID, WorkflowLaunchID: launch.WorkflowLaunchID, Backend: session.BackendOwned, PID: client.PID(), Assistant: h.assistant(), CWD: req.Cwd, Label: req.Name, ConversationID: client.SessionID(), Binding: session.BindingProtocol, State: session.StateIdle, Evidence: session.EvidenceStructured, Activity: session.Activity{At: now, Evidence: session.EvidenceStructured}, Observation: session.Observation{ObservedAt: now, Provenance: "owned", Freshness: session.FreshnessCurrent}}
	if err := c.saveState(); err != nil {
		c.mu.Unlock()
		return session.Session{}, err
	}
	historySaved = true
	row := c.row
	c.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil || ctx.Err() != nil {
		return session.Session{}, refusal("closed")
	}
	h.rows[row.ID] = c
	keep = true
	return row, nil
}

func (h *Host) lookup(s session.Session) (*conversation, error) {
	if s.Backend != session.BackendOwned || s.Binding != session.BindingProtocol || s.Assistant != h.assistant() {
		return nil, refusal("identity_changed")
	}
	h.mu.Lock()
	c := h.rows[s.ID]
	h.mu.Unlock()
	if c == nil {
		return nil, refusal("not_found")
	}
	c.mu.Lock()
	matches := c.row.ConversationID == s.ConversationID && c.row.CWD == s.CWD && (c.store != nil || c.row.PID == s.PID)
	c.mu.Unlock()
	if !matches {
		return nil, refusal("identity_changed")
	}
	return c, nil
}
func (h *Host) OwnsProtocol(s session.Session) bool {
	c, err := h.lookup(s)
	if err != nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.hidden
}
func (h *Host) Inventory(ctx context.Context) (session.Inventory, error) {
	now := time.Now()
	inv := session.Inventory{Complete: true, Provenance: "owned", ObservedAt: now, Sessions: []session.Session{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.rows {
		c.mu.Lock()
		if c.hidden {
			c.mu.Unlock()
			continue
		}
		row := c.row
		if c.permission != nil && !c.permission.Active() {
			c.permission = nil
		}
		if c.permission != nil {
			row.Menu = permissionMenu(c.permission)
			row.State = session.StateWaiting
			row.Line = session.MenuRevision(*row.Menu)
		} else {
			hasBgTasks := c.watch != nil && len(c.watch.tasks) > 0
			hasActiveTools := len(c.activeTools) > 0
			working := c.busy || c.nativeTurn || hasBgTasks || hasActiveTools || row.State == session.StateWorking
			if working {
				row.State = session.StateWorking
				if row.Line == "" {
					row.Line = c.workingLine()
				}
				if hasBgTasks {
					for taskID, desc := range c.watch.descriptions {
						row.Shells = append(row.Shells, session.Shell{
							ID:      taskID,
							Command: desc,
							At:      c.row.Activity.At,
						})
					}
				}
			}
		}
		row.Shells = append(row.Shells, c.grokShells()...)
		if c.client != nil && c.client.Err() != nil {
			row.Menu = nil
			row.State = session.StateUnknown
			// Shutdown closes every process itself; Shutdown already saved
			// what was running. A process it closed did not die mid-turn.
			if !c.uncertain && !h.closed {
				c.uncertain = true
				c.row.State = session.StateUnknown
				_ = c.saveState()
				_ = c.settleUnreportedTools()
			}
		}
		row.Activity.PromptCompletedAt = c.promptCompletion()
		c.mu.Unlock()
		row.Observation = session.Observation{ObservedAt: now, Provenance: "owned", Freshness: session.FreshnessCurrent}
		inv.Sessions = append(inv.Sessions, row)
	}
	return inv, nil
}

func (c *conversation) workingLine() string {
	if c.watch != nil && len(c.watch.descriptions) > 0 {
		for _, desc := range c.watch.descriptions {
			if desc != "" {
				return cleanWorkingLine(desc)
			}
		}
	}
	if c.store != nil && c.store.db != nil {
		for id := range c.activeTools {
			ordinal, e, err := c.readEntry(0, id)
			if err == nil && ordinal != 0 && toolStillRunning(e) && e.Activity != nil && e.Activity.Title != "" {
				return cleanWorkingLine(e.Activity.Title)
			}
		}
	} else {
		for id := range c.activeTools {
			if idx, ok := c.tools[id]; ok && idx >= 0 && idx < len(c.entries) {
				e := c.entries[idx]
				if toolStillRunning(e) && e.Activity != nil && e.Activity.Title != "" {
					return cleanWorkingLine(e.Activity.Title)
				}
			}
		}
	}
	return "Working…"
}

func cleanWorkingLine(line string) string {
	line = strings.TrimSpace(line)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > 80 {
		line = line[:77] + "..."
	}
	return line
}

// SendProtocol keeps the normal operation check immediately before the single
// pipe write. Its receipt says accepted; the owned job separately completes the
// model turn. Cancellation after acceptance never replays the prompt.
//
// A message sent while a turn runs is accepted into the conversation's saved
// queue instead of being refused, the way Claude Code and Codex take input
// mid-turn, and is sent as its own prompt after the turn ends (queue.go).
func (h *Host) SendProtocol(ctx context.Context, s session.Session, text string, before func() error) error {
	return h.sendProtocol(ctx, s, text, nil, before, protocolQueue)
}

func (h *Host) SendBoundProtocol(ctx context.Context, s session.Session, text string, before func() error) error {
	return h.sendProtocol(ctx, s, text, nil, before, protocolBound)
}

// SendProtocolPictures sends text and pictures as one native prompt, with each
// picture as an ACP image block. The paths are normalized PNG or JPEG files the
// caller keeps; they are read when the prompt is written, so a message queued
// behind a running turn keeps only its paths. An agent that did not advertise
// promptCapabilities.image refuses it before any write.
func (h *Host) SendProtocolPictures(ctx context.Context, s session.Session, text string, pictures []string, before func() error) error {
	if len(pictures) == 0 {
		return h.sendProtocol(ctx, s, text, nil, before, protocolQueue)
	}
	// Refused when they are accepted, not when a queued prompt is written:
	// a receipt for a message that can never be sent is not a receipt.
	if err := picturesFit(text, pictures); err != nil {
		return err
	}
	return h.sendProtocol(ctx, s, text, pictures, before, protocolQueue)
}

// pictureFrameReserve is room in one ACP frame for the JSON envelope and a
// first turn's embedded launch context, which the picture budget leaves free.
const pictureFrameReserve = 512 << 10

// picturesFit refuses pictures whose base64 cannot fit one MaxFrameBytes
// prompt with their words. The client still checks the exact frame.
func picturesFit(text string, pictures []string) error {
	total := int64(2*len(text) + pictureFrameReserve)
	for _, p := range pictures {
		info, err := os.Stat(p)
		if err != nil || info.Size() == 0 {
			return refusal("picture_unavailable")
		}
		total += (info.Size() + 2) / 3 * 4
	}
	if total > MaxFrameBytes {
		return refusal("pictures_too_large")
	}
	return nil
}

// readPictures loads the pictures of one prompt, typed by their bytes.
func readPictures(paths []string) ([]antigravityprocess.PromptImage, error) {
	images := make([]antigravityprocess.PromptImage, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil || len(data) == 0 {
			return nil, refusal("picture_unavailable")
		}
		mime := "image/png"
		if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
			mime = "image/jpeg"
		}
		images = append(images, antigravityprocess.PromptImage{MimeType: mime, Data: data})
	}
	return images, nil
}

type protocolSendMode uint8

const (
	protocolQueue protocolSendMode = iota
	protocolDirect
	protocolBound
)

func (h *Host) sendProtocol(ctx context.Context, s session.Session, text string, pictures []string, before func() error, mode protocolSendMode) error {
	if text == "" && len(pictures) == 0 {
		return refusal("empty_text")
	}
	if h.assistant() == session.AssistantGrok && grokControlDraft(text) {
		return refusal("unsupported_command")
	}
	if len(pictures) > 0 {
		// A control command with pictures attached is neither a command nor a prompt.
		command := strings.TrimSpace(text)
		if configCommand(command) || command == "/usage" || command == "/quota" || strings.HasPrefix(command, "/usage ") || strings.HasPrefix(command, "/quota ") {
			return refusal("unsupported_command")
		}
	}
	c, err := h.lookup(s)
	if err != nil {
		return err
	}
	command := strings.TrimSpace(text)
	if command == "/usage" || command == "/quota" || strings.HasPrefix(command, "/usage ") || strings.HasPrefix(command, "/quota ") {
		if command != "/usage" && command != "/quota" {
			return refusal("unsupported_command")
		}
		if before != nil {
			if err := before(); err != nil {
				return err
			}
		}
		return h.RefreshQuota(ctx, s)
	}
	if mode == protocolQueue && !configCommand(text) {
		c.mu.Lock()
		// Only a running turn ends and sends the queue. Opening, a model or
		// mode change and a quota read are short and still answer busy.
		queue := c.draining || len(c.queued) > 0 ||
			c.busy && (c.row.State == session.StateWorking || c.row.State == session.StateWaiting)
		c.mu.Unlock()
		if queue {
			return h.enqueue(c, text, pictures, before)
		}
	}
	if err = h.resumeForSend(ctx, s, c, mode); err != nil {
		return err
	}
	if handled, err := h.handlePromptConfig(ctx, c, text, before); handled {
		return err
	}
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		return refusal("closed")
	}
	c.mu.Lock()
	if c.hidden || c.client == nil {
		c.mu.Unlock()
		h.mu.Unlock()
		return refusal("closed")
	}
	client := c.client
	if c.busy || c.row.State != session.StateIdle ||
		(mode == protocolBound && (c.draining || len(c.queued) > 0)) {
		c.mu.Unlock()
		h.mu.Unlock()
		return refusal("busy")
	}
	if len(pictures) > 0 && !client.AcceptsImages() {
		c.mu.Unlock()
		h.mu.Unlock()
		return refusal("images_unsupported")
	}
	encoded, _ := json.Marshal(contract.TranscriptEntry{Role: "user", Text: text, At: time.Now().Unix()})
	if len(encoded)+2 > MaxViewBytes {
		c.mu.Unlock()
		h.mu.Unlock()
		return refusal("text_too_large")
	}
	var images []antigravityprocess.PromptImage
	if len(pictures) > 0 {
		var err error
		if images, err = readPictures(pictures); err != nil {
			c.mu.Unlock()
			h.mu.Unlock()
			return err
		}
	}
	inject := c.launchContext.Text != "" && c.injected == nil
	launch := c.launchContext
	assistant := c.row.Assistant
	c.busy = true
	c.nativeTurn = false
	c.activeTools = nil
	c.activeToolBytes = 0
	c.endMarked = false
	c.replyEnded = false
	c.lastKind = ""
	c.writeGate = make(chan struct{})
	c.mu.Unlock()
	h.jobs.Add(1)
	h.mu.Unlock()
	accepted := make(chan struct{})
	done := make(chan struct{})
	var outcome error
	c.timedOut.Store(false)
	c.endedFinished.Store(false)
	go func() {
		defer h.jobs.Done()
		defer close(done)
		notify := false
		defer func() {
			c.mu.Lock()
			c.busy = false
			c.activeTools = nil
			c.activeToolBytes = 0
			if c.writeGate != nil {
				close(c.writeGate)
				c.writeGate = nil
			}
			row := c.row
			next := c.afterTurn(h.ctx.Err() != nil)
			c.mu.Unlock()
			if next {
				// The person is told when the queue is empty, not between its turns.
				h.jobs.Add(1)
				go func() {
					defer h.jobs.Done()
					h.drainNext(c)
				}()
				return
			}
			if notify && h.ctx.Err() == nil && h.opts.TurnComplete != nil {
				h.opts.TurnComplete(h.ctx, row)
			}
		}()
		if ctx.Err() != nil {
			outcome = refusal("cancelled")
			return
		}
		// Only the initial acceptance uses the HTTP context. The model response is
		// owned by the daemon and survives the caller disconnecting after acceptance.
		turn, cancel := context.WithCancel(h.ctx)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		promptText, contextText := withReminder(text, launch.Reminder), ""
		if inject {
			promptText = text
			if assistant == session.AssistantGrok {
				contextText = launch.Text
			} else {
				promptText = inlineContext(launch.Text, text)
			}
		}
		watchdogDone := make(chan struct{})
		defer close(watchdogDone)
		result, err := client.PromptImagesChecked(turn, promptText, launch.URI, contextText, images, func() error {
			if before != nil {
				if err := before(); err != nil {
					return err
				}
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.storeErr != nil {
				return c.storeErr
			}
			// Persist uncertainty before the pipe write. A crash never replays a prompt.
			c.uncertain = true
			if inject {
				c.injected = &injectedTurn{OriginalText: text}
			}
			return c.saveState()
		}, func() {
			stop()
			c.touchActivity()
			inactivityTimeout := h.opts.InactivityTimeout
			if inactivityTimeout <= 0 {
				inactivityTimeout = DefaultInactivityTimeout
			}
			turnEndGrace := h.opts.TurnEndGrace
			if turnEndGrace <= 0 {
				turnEndGrace = DefaultTurnEndGrace
			}
			interval := inactivityTimeout / 2
			if interval < 10*time.Millisecond {
				interval = 10 * time.Millisecond
			} else if interval > time.Second {
				interval = time.Second
			}
			h.jobs.Add(1)
			go func(cl *antigravityprocess.Client) {
				defer h.jobs.Done()
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-watchdogDone:
						return
					case <-h.ctx.Done():
						return
					case <-turn.Done():
						return
					case <-ticker.C:
						c.mu.Lock()
						isWorking := c.row.State == session.StateWorking
						hasPerm := c.permission != nil && c.permission.Active()
						hasTool := len(c.activeTools) > 0
						marked := c.endMarked
						replied := c.replyEnded
						c.mu.Unlock()

						if hasPerm || hasTool {
							c.touchActivity()
							continue
						}
						if !isWorking {
							return
						}
						last := c.lastActivity.Load()
						if h.assistant() != session.AssistantGrok && marked && time.Since(time.Unix(0, last)) >= turnEndGrace {
							// The model said it finished and nothing has arrived since.
							c.endedFinished.Store(true)
							c.timedOut.Store(true)
							_ = cl.Interrupt(context.Background(), nil)
							return
						}
						if time.Since(time.Unix(0, last)) >= inactivityTimeout && !h.watchdogPausedBySubagent(c, inactivityTimeout) {
							// A reply that ended in text with nothing running is a
							// finished turn the runtime did not report, not a failure.
							c.endedFinished.Store(replied && h.assistant() != session.AssistantGrok)
							c.timedOut.Store(true)
							_ = cl.Interrupt(context.Background(), nil)
							return
						}
					}
				}
			}(client)

			c.mu.Lock()
			c.row.State = session.StateWorking
			c.resetPromptProjection()
			c.append(contract.TranscriptEntry{Role: "user", Text: text, ImageCount: int64(len(images)), At: time.Now().Unix()})
			c.startPromptTurn()
			close(c.writeGate)
			c.writeGate = nil
			row := c.row
			c.mu.Unlock()
			close(accepted)
			if h.ctx.Err() == nil && h.opts.PromptAccepted != nil {
				h.jobs.Add(1)
				go func(r session.Session) {
					defer h.jobs.Done()
					h.opts.PromptAccepted(h.ctx, r)
				}(row)
			}
		})
		stop()
		c.mu.Lock()
		defer c.mu.Unlock()
		outcome = err
		c.permission = nil
		if h.assistant() == session.AssistantGrok && c.timedOut.Load() {
			c.row.State, c.uncertain = session.StateUnknown, true
			c.append(contract.TranscriptEntry{Role: "error", Text: "grok_turn_inactivity_timeout", At: time.Now().Unix()})
			_ = c.saveState()
			return
		}
		if err != nil {
			var local interface{ BeforeWrite() bool }
			if errors.As(err, &local) && local.BeforeWrite() {
				c.row.State = session.StateIdle
				if inject {
					c.injected = nil
				}
				c.uncertain = false
				_ = c.saveState()
				return
			}
			if c.timedOut.Load() {
				c.row.State = session.StateIdle
				c.uncertain = false
				if c.client != nil && c.client.Err() != nil {
					_ = c.client.Close()
					c.client = nil
					c.row.PID = 0
				}
				if c.endedFinished.Load() {
					notify = c.storeErr == nil
				} else {
					c.append(contract.TranscriptEntry{Role: "error", Text: "antigravity_turn_inactivity_timeout", At: time.Now().Unix()})
				}
				_ = c.saveState()
				return
			}
			c.row.State = session.StateUnknown
			c.uncertain = true
			// The host is closing: the daemon may cancel its context before
			// Shutdown runs, killing the worker under this turn. That is a
			// restart, not a failure; the next start wakes it (continue.go).
			if h.ctx.Err() != nil && h.assistant() != session.AssistantGrok && !c.stopping && !c.hidden {
				c.interrupted = true
				_ = c.saveState()
				return
			}
			text := h.turnFailureText(err)
			if h.assistant() == session.AssistantGrok {
				// The process is gone or the prompt failed: nothing reports the
				// tools still shown as running, so they are settled as cancelled.
				if cerr := c.cancelActiveTools(); cerr != nil {
					outcome, c.storeErr = cerr, cerr
				}
				// Grok work is never resumed after a restart, so say why it stopped.
				if h.ctx.Err() != nil && !c.stopping && !c.hidden {
					text = "grok_turn_interrupted_by_restart"
				}
			}
			c.append(contract.TranscriptEntry{Role: "error", Text: text, At: time.Now().Unix()})
			_ = c.saveState()
			return
		}
		if h.assistant() == session.AssistantGrok && result.StopReason == "cancelled" && c.storeErr == nil {
			if err := c.cancelActiveTools(); err != nil {
				outcome, c.storeErr = err, err
			}
		}
		c.row.State = session.StateIdle
		c.uncertain = false
		if c.storeErr != nil {
			c.row.State = session.StateUnknown
			c.uncertain = true
		}
		var saveErr error
		if result.StopReason == "end_turn" && c.storeErr == nil {
			saveErr = c.recordNoticeRead(text)
		} else {
			saveErr = c.saveState()
		}
		if saveErr != nil {
			outcome, c.storeErr = saveErr, saveErr
			c.row.State, c.uncertain = session.StateUnknown, true
		}
		marked := c.endedFinished.Load()
		if result.StopReason != "end_turn" && result.StopReason != "cancelled" && !marked {
			c.append(contract.TranscriptEntry{Role: "error", Text: "antigravity_turn_did_not_end_normally", At: time.Now().Unix()})
		}
		if result.StopReason != "end_turn" && c.timedOut.Load() && !marked {
			c.append(contract.TranscriptEntry{Role: "error", Text: "antigravity_turn_inactivity_timeout", At: time.Now().Unix()})
			_ = c.saveState()
		}
		notify = (result.StopReason == "end_turn" || marked) && c.storeErr == nil
		c.completePromptTurn(result.StopReason == "end_turn")
		if notify && h.ctx.Err() == nil {
			h.watchBackground(c)
		}
	}()
	select {
	case <-accepted:
		return nil
	case <-done:
		select {
		case <-accepted:
			return nil
		default:
			return outcome
		}
	}
}

func (h *Host) handlePromptConfig(ctx context.Context, c *conversation, text string, before func() error) (bool, error) {
	switch {
	case text == "/model" || strings.HasPrefix(text, "/model "):
		return true, h.selectModel(ctx, c, strings.TrimSpace(strings.TrimPrefix(text, "/model ")), before)
	case text == "/effort" || strings.HasPrefix(text, "/effort "):
		c.mu.Lock()
		id := c.effortConfigID()
		c.mu.Unlock()
		return true, h.selectConfig(ctx, c, id, strings.TrimSpace(strings.TrimPrefix(text, "/effort ")), before)
	}
	return false, nil
}
func (h *Host) Send(ctx context.Context, s session.Session, text string) error {
	return h.SendProtocol(ctx, s, text, nil)
}
func (h *Host) Interrupt(ctx context.Context, s session.Session) error {
	return h.InterruptProtocol(ctx, s, nil)
}
func (h *Host) Reveal(context.Context, session.Session, bool) error {
	return refusal("terminal_unavailable")
}

func (h *Host) NativeTerminalIdentity(ctx context.Context, s session.Session) (string, error) {
	c, err := h.lookup(s)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return "", refusal("session_closed")
	}
	return fmt.Sprintf("acp:%s:%d:%s", c.generation, c.revision, c.row.State), nil
}

func (h *Host) Keystroke(ctx context.Context, s session.Session, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	if len(b) == 1 && b[0] == 0x1b {
		return h.Interrupt(ctx, s)
	}
	if len(b) == 1 && (b[0] == '\r' || b[0] == '\n') {
		return nil
	}
	return h.SendProtocol(ctx, s, string(b), nil)
}

func (h *Host) Screen(ctx context.Context, s session.Session, cols int) (string, bool) {
	c, err := h.lookup(s)
	if err != nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	var sb strings.Builder
	sb.WriteString("\x1b[1;36m[Gemini · Antigravity ACP Session]\x1b[0m\r\n")
	sb.WriteString(fmt.Sprintf("\x1b[90mWorkspace:\x1b[0m %s\r\n", c.row.CWD))

	stateColor := "\x1b[32m"
	switch c.row.State {
	case session.StateWorking:
		stateColor = "\x1b[33m"
	case session.StateWaiting:
		stateColor = "\x1b[35m"
	}
	sb.WriteString(fmt.Sprintf("\x1b[90mState:\x1b[0m     %s%s\x1b[0m", stateColor, c.row.State))
	if c.model != "" {
		sb.WriteString(fmt.Sprintf("  \x1b[90mModel:\x1b[0m %s", c.model))
	}
	if c.effort != "" {
		sb.WriteString(fmt.Sprintf("  \x1b[90mThinking:\x1b[0m %s", c.effort))
	}
	sb.WriteString("\r\n\x1b[90m" + strings.Repeat("─", 50) + "\x1b[0m\r\n")

	if c.busy || c.row.State == session.StateWorking {
		sb.WriteString("\x1b[1;33m● Working on task...\x1b[0m\r\n")
	} else if c.row.State == session.StateWaiting {
		sb.WriteString("\x1b[1;35m? Waiting for confirmation / input\x1b[0m\r\n")
	} else {
		sb.WriteString("\x1b[90mReady for input.\x1b[0m\r\n")
	}

	var recentLines []string
	if c.store != nil {
		rows, err := c.store.db.QueryContext(ctx, `SELECT body FROM entries WHERE id=? AND generation=? ORDER BY ordinal DESC LIMIT 6`, c.row.ID, c.generation)
		if err == nil {
			var bodies [][]byte
			for rows.Next() {
				var b []byte
				if rows.Scan(&b) == nil {
					bodies = append(bodies, b)
				}
			}
			rows.Close()
			for i := len(bodies) - 1; i >= 0; i-- {
				var e contract.TranscriptEntry
				if json.Unmarshal(bodies[i], &e) == nil && e.Text != "" {
					prefix := "\x1b[34m[User]\x1b[0m "
					if e.Role == "assistant" {
						prefix = "\x1b[32m[Gemini]\x1b[0m "
					} else if e.Role == "tool" {
						prefix = "\x1b[33m[Tool]\x1b[0m "
					}
					snippet := strings.ReplaceAll(e.Text, "\r\n", " ")
					snippet = strings.ReplaceAll(snippet, "\n", " ")
					if len(snippet) > 80 {
						snippet = snippet[:77] + "..."
					}
					recentLines = append(recentLines, prefix+snippet)
				}
			}
		}
	} else {
		start := 0
		if len(c.entries) > 6 {
			start = len(c.entries) - 6
		}
		for _, e := range c.entries[start:] {
			if e.Text != "" {
				prefix := "\x1b[34m[User]\x1b[0m "
				if e.Role == "assistant" {
					prefix = "\x1b[32m[Gemini]\x1b[0m "
				} else if e.Role == "tool" {
					prefix = "\x1b[33m[Tool]\x1b[0m "
				}
				snippet := strings.ReplaceAll(e.Text, "\r\n", " ")
				snippet = strings.ReplaceAll(snippet, "\n", " ")
				if len(snippet) > 80 {
					snippet = snippet[:77] + "..."
				}
				recentLines = append(recentLines, prefix+snippet)
			}
		}
	}

	if len(recentLines) > 0 {
		sb.WriteString("\r\n\x1b[90m--- Recent History ---\x1b[0m\r\n")
		for _, line := range recentLines {
			sb.WriteString(line + "\r\n")
		}
	}

	sb.WriteString("\x1b[90m" + strings.Repeat("─", 50) + "\x1b[0m\r\n")
	sb.WriteString("\x1b[90mCommands: /model <id> · /effort <level> · /status · /help\x1b[0m\r\n")

	return sb.String(), true
}
func (h *Host) Close(ctx context.Context, s session.Session) error {
	// The caller has authorized closing this exact owned conversation. Stop
	// its worker even during a prompt or metadata RPC, keeping the same history
	// and the stopping fence instead of clearing another operation's busy lease.
	if err := h.Stop(ctx, s); err != nil {
		return err
	}
	h.mu.Lock()
	if c := h.rows[s.ID]; c != nil && c.store == nil {
		delete(h.rows, s.ID)
	}
	h.mu.Unlock()
	return nil
}
func (h *Host) Shutdown() error {
	var err error
	h.mu.Lock()
	h.closed = true
	var clients []*antigravityprocess.Client
	for _, c := range h.rows {
		c.mu.Lock()
		if c.busy && c.row.State != session.StateIdle && !c.hidden && !c.interrupted {
			// Recorded before the process is closed, so the turn's own
			// failure path cannot save a row without it. A turn whose reply
			// already ended reads idle while its job is still unwinding; it
			// was not interrupted and is not woken.
			c.interrupted = true
			err = errors.Join(err, c.saveState())
		}
		if c.client != nil {
			if c.client.Err() != nil && !c.uncertain {
				c.uncertain = true
				c.row.State = session.StateUnknown
				err = errors.Join(err, c.saveState())
			}
			clients = append(clients, c.client)
		}
		c.mu.Unlock()
	}
	h.cancel()
	h.mu.Unlock()
	for _, c := range clients {
		err = errors.Join(err, c.Close())
	}
	h.jobs.Wait()
	if h.trace != nil {
		err = errors.Join(err, h.trace.close())
	}
	h.mu.Lock()
	clear(h.rows)
	h.mu.Unlock()
	if h.store != nil {
		err = errors.Join(err, h.store.db.Close())
	}
	return err
}

func (c *conversation) changed() {
	c.revision++
	c.row.Activity = session.Activity{At: time.Now(), Evidence: session.EvidenceStructured}
}
func (c *conversation) append(e contract.TranscriptEntry) {
	if c.store != nil {
		c.ordinal++
		c.changed()
		if err := c.saveEntry(c.ordinal, "", e); err != nil {
			c.storeErr = err
		}
		return
	}
	c.entries = append(c.entries, e)
	c.changed()
	c.bound()
}
func (c *conversation) bound() {
	// Charge serialized entries and retained exact tool IDs to the same budget.
	// Evict whole entries, including an oversized single entry, with an explicit
	// truncation receipt. Clear the backing slot so evicted payload is released.
	raw, _ := json.Marshal(c.entries)
	c.bytes = len(raw)
	for id := range c.tools {
		c.bytes += len(id)
	}
	for c.bytes > MaxViewBytes && len(c.entries) > 0 {
		if c.entries[0].Role == "user" {
			delete(c.noticeReads, nativeNoticeID(c.entries[0].Text))
		}
		c.entries[0] = contract.TranscriptEntry{}
		c.entries = c.entries[1:]
		c.omitted++
		c.textIndex--
		for id, index := range c.tools {
			if index == 0 {
				delete(c.tools, id)
			} else {
				c.tools[id] = index - 1
			}
		}
		raw, _ = json.Marshal(c.entries)
		c.bytes = len(raw)
		for id := range c.tools {
			c.bytes += len(id)
		}
	}
	if len(c.entries) == 0 {
		c.entries = nil
	}
}
func (c *conversation) update(ctx context.Context, frame json.RawMessage) error {
	c.touchActivity()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	gate := c.writeGate
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Bootstrap notifications precede any user prompt; they are not a transcript.
	if c.client == nil {
		return nil
	}
	if c.store != nil && c.row.ConversationID == "" {
		return nil
	}
	id := c.client.SessionID()
	if id == "" {
		return nil
	}
	u, err := antigravityacp.DecodeSessionUpdate(frame, id)
	if err != nil {
		return err
	}
	if u.Kind == "config_option_update" {
		var envelope struct {
			Params struct {
				Update json.RawMessage `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal(frame, &envelope) != nil {
			return refusal("invalid_config")
		}
		return c.readMetadata(envelope.Params.Update, false)
	}
	c.cleanReplayContext(&u)
	if u.Ignored {
		return nil
	}
	if c.row.State == session.StateWorking && !c.replaying && u.Tool != nil {
		if err := c.trackActiveTool(u.Tool, u.Kind == "tool_call"); err != nil {
			return err
		}
	}
	if c.row.State == session.StateWorking && !c.replaying && (u.Kind == "agent_message_chunk" || u.Kind == "agent_thought_chunk") {
		c.modelMovedOn()
	}
	if u.Tool != nil || u.Kind == "agent_thought_chunk" {
		c.endMarked = false
	}
	if c.row.State == session.StateWorking && !c.replaying {
		c.noteReplyEnd(u.Kind)
	}
	if c.store != nil {
		return c.project(u)
	}
	switch {
	case u.Context != nil:
		c.context = *u.Context
		c.contextKnown = true
	case u.Tool != nil:
		d := u.Tool
		index, ok := c.tools[d.ToolCallID]
		if !ok {
			index = len(c.entries)
			c.entries = append(c.entries, contract.TranscriptEntry{Role: "tool", Activity: &contract.TranscriptActivity{Kind: "called", DurationMs: -1, Actions: []contract.TranscriptAction{}}, At: time.Now().Unix()})
			c.tools[d.ToolCallID] = index
		}
		applyToolDelta(&c.entries[index], d)
		c.textIndex = -1
		c.changed()
		c.bound()
	case u.Kind == "agent_message_chunk" || u.Kind == "user_message_chunk" && c.replaying:
		role := "assistant"
		if u.Kind == "user_message_chunk" {
			role = "user"
		}
		if c.textRole != role {
			c.textIndex = -1
		}
		c.textRole = role
		if u.Text == "" {
			return nil
		}
		if c.textIndex < 0 || c.textIndex >= len(c.entries) {
			c.entries = append(c.entries, contract.TranscriptEntry{Role: role, At: time.Now().Unix()})
			c.textIndex = len(c.entries) - 1
		}
		c.entries[c.textIndex].Text += u.Text
		if role == "assistant" && c.row.Assistant != session.AssistantGrok {
			var found bool
			c.entries[c.textIndex].Text, found = stripTurnEnd(c.entries[c.textIndex].Text)
			c.noteTurnEnd(found, u.Text)
		}
		c.changed()
		if role == "assistant" {
			c.notePromptReply(int64(c.omitted + c.textIndex + 1))
		}
		c.bound()
		// Thought chunks remain distinct and are not presented as assistant replies.
	}
	if c.bytes > MaxViewBytes {
		return refusal("view_too_large")
	}
	return nil
}

// Transcript is a complete retained snapshot. It deliberately offers no byte
// cursors or durable-history claim; revisions change on real view mutations.
func (h *Host) Transcript(s session.Session, limit int) (contract.TranscriptPage, error) {
	return h.TranscriptPage(context.Background(), s, limit, 0, "")
}
func (c *conversation) memoryTranscript(s session.Session, limit int) contract.TranscriptPage {
	start := 0
	if limit > 0 && len(c.entries) > limit {
		start = len(c.entries) - limit
	}
	raw, _ := json.Marshal(c.entries[start:])
	var entries []contract.TranscriptEntry
	_ = json.Unmarshal(raw, &entries)
	if entries == nil {
		entries = []contract.TranscriptEntry{}
	}
	page := contract.TranscriptPage{ID: s.ID, Entries: entries, Evidence: contract.EvidenceStructured, Signature: fmt.Sprintf("acp2:%s:%d", c.generation, c.revision)}
	if omitted := c.omitted + start; omitted > 0 {
		page.Truncation = &contract.TranscriptTruncation{Reason: "transcript_byte_budget", EntriesOmittedCount: int64(omitted), BudgetBytes: MaxViewBytes}
	}
	return page
}
func (h *Host) Stats() (sessions int, viewBytes int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.rows {
		c.mu.Lock()
		if c.client != nil {
			sessions++
		}
		viewBytes += c.bytes
		c.mu.Unlock()
	}
	return
}

func (h *Host) HistoryConnectionStats() (open, inUse int, waits int64, waited time.Duration) {
	if h.store == nil {
		return
	}
	st := h.store.db.Stats()
	return st.OpenConnections, st.InUse, st.WaitCount, st.WaitDuration
}

func (h *Host) HistoryConnections() int {
	if h.store == nil {
		return 0
	}
	return h.store.db.Stats().OpenConnections
}

// noteOffer is called under h.mu; a nil or older offer is ignored.
func (h *Host) noteOffer(k *knownConfig, at time.Time) {
	if k == nil || h.offer != nil && at.Before(h.offerAt) {
		return
	}
	h.offer, h.offerAt = k, at
}

func (h *Host) Facts(s session.Session) (Facts, error) {
	c, err := h.lookup(s)
	if err != nil {
		return Facts{}, err
	}
	// Lock order is h.mu before c.mu: read the shared offer first, and record
	// this conversation's live offer only after c.mu is released.
	h.mu.Lock()
	shared := h.offer
	h.mu.Unlock()
	var live *knownConfig
	defer func() {
		if live != nil {
			h.mu.Lock()
			h.noteOffer(live, time.Now())
			h.mu.Unlock()
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	var limits *contract.SessionLimits
	if h.assistant() == session.AssistantGrok {
		limits = &contract.SessionLimits{Windows: []contract.SessionLimitWindow{}, UnknownReason: contract.AssistantUnknownReasonNoReading, Detail: "Grok"}
	} else {
		limits = quotaSnapshot(c.quota, time.Now())
	}
	f := Facts{Model: c.model, Models: append([]contract.SessionModel{}, c.models...), Effort: c.effort, Efforts: append([]string(nil), c.efforts...), Limits: limits}
	if own := c.knownConfig(); own != nil {
		if c.client != nil {
			live = own
		}
	} else if c.client == nil {
		if shared != nil {
			// Not this conversation's reading: what runs is unknown until it
			// reconnects, except a choice the person already made here.
			f.Model, f.Effort = c.chosenModel, c.chosenEffort
			f.Models = append([]contract.SessionModel{}, shared.Models...)
			f.Efforts = append([]string(nil), shared.Efforts...)
		}
	}
	f.Protocol = &contract.SessionProtocol{Phase: "not_connected"}
	if c.client != nil {
		// Both are an owned metadata-only snapshot. No raw frame can enter it.
		raw, _ := json.Marshal(c.client.Lifecycle())
		if err := json.Unmarshal(raw, f.Protocol); err != nil {
			return Facts{}, refusal("invalid_lifecycle")
		}
	}
	f.Protocol.TraceEnabled = h.opts.RawTrace
	if err := h.wireError(); err != "" {
		f.Protocol.TraceError = err
	}
	if c.contextKnown {
		reading := c.context
		f.Context = &reading
	}
	return f, nil
}
