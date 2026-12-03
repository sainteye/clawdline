package antigravitysession

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/antigravityacp"
	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Resume restores only a locally owned exact native identity under its original
// cwd/profile. It never sends a prompt, discovers credentials, or creates a
// replacement native session. Stored rows are readable before authentication.
func (h *Host) Resume(ctx context.Context, cwd, conversationID string) (session.Session, error) {
	return h.restore(ctx, cwd, conversationID, false, false)
}

type resumeFailure struct{ err error }

func (e *resumeFailure) Error() string     { return "antigravity_session_resume_failed: " + e.err.Error() }
func (e *resumeFailure) BeforeWrite() bool { return true }
func (e *resumeFailure) Unwrap() error     { return e.err }

// resumeForSend ensures a live worker exists before prompt submission. Bound
// Bot follow-ups refuse closed/hidden conversations instead of unhiding them,
// recover dead/uncertain idle workers through restore, and preserve resume
// failure causes as pre-write errors so the broker never treats them as
// uncertain deliveries.
func (h *Host) resumeForSend(ctx context.Context, s session.Session, c *conversation, mode protocolSendMode) error {
	if mode != protocolBound {
		_, err := h.Resume(ctx, s.CWD, s.ConversationID)
		return err
	}
	c.mu.Lock()
	hidden := c.hidden
	needsResume := !c.stopping && (c.client == nil || c.client.Err() != nil || c.uncertain)
	c.mu.Unlock()
	if hidden {
		return refusal("closed")
	}
	if !needsResume {
		return nil
	}
	if _, err := h.restore(ctx, s.CWD, s.ConversationID, false, true); err != nil {
		var local interface{ BeforeWrite() bool }
		if errors.As(err, &local) && local.BeforeWrite() {
			return err
		}
		log.Printf("antigravity: bound resume for %s failed: %v", s.ID, err)
		return &resumeFailure{err: err}
	}
	return nil
}

// Import is an explicit upgrade/adoption operation. The native listing must
// verify both the complete identity and cwd before any history is loaded.
func (h *Host) Import(ctx context.Context, cwd, conversationID string) (session.Session, error) {
	return h.restore(ctx, cwd, conversationID, true, false)
}

func (h *Host) restore(ctx context.Context, cwd, conversationID string, allowImport, refuseHidden bool) (session.Session, error) {
	if !filepath.IsAbs(cwd) || conversationID == "" {
		return session.Session{}, refusal("invalid_identity")
	}
	cwd = filepath.Clean(cwd)
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		return session.Session{}, refusal("closed")
	}
	var c *conversation
	for _, candidate := range h.rows {
		candidate.mu.Lock()
		matches := candidate.row.CWD == cwd && candidate.row.ConversationID == conversationID
		candidate.mu.Unlock()
		if matches {
			c = candidate
			break
		}
	}
	importing := c == nil && allowImport && h.store != nil
	if c == nil && importing {
		now := time.Now()
		c = &conversation{store: h.store, profile: filepath.Clean(h.opts.AccountDir), generation: rand.Text(), tools: map[string]int{}, textIndex: -1,
			row: session.Session{ID: "owned:acp:" + rand.Text(), Backend: session.BackendOwned, Assistant: h.assistant(), CWD: cwd, ConversationID: conversationID, Binding: session.BindingProtocol, State: session.StateUnknown, Evidence: session.EvidenceStructured, Activity: session.Activity{At: now, Evidence: session.EvidenceStructured}}}
	}
	if c == nil {
		h.mu.Unlock()
		return session.Session{}, refusal("not_found")
	}
	c.mu.Lock()
	if refuseHidden && c.hidden {
		c.mu.Unlock()
		h.mu.Unlock()
		return session.Session{}, refusal("closed")
	}
	if !c.stopping && c.client != nil && c.client.Err() == nil && !c.uncertain {
		var err error
		if c.hidden {
			c.hidden = false
			err = c.saveState()
		}
		row := c.row
		c.mu.Unlock()
		h.mu.Unlock()
		return row, err
	}
	if c.busy || c.stopping {
		c.mu.Unlock()
		h.mu.Unlock()
		return session.Session{}, refusal("busy")
	}
	if h.opening {
		c.mu.Unlock()
		h.mu.Unlock()
		return session.Session{}, refusal("unavailable")
	}
	opCtx, opCancel := context.WithCancel(ctx)
	opDone := make(chan struct{})
	c.busy = true
	c.opCancel = opCancel
	c.opDone = opDone
	h.opening = true
	h.jobs.Add(1)
	oldClient := c.client
	c.client = nil
	stage := &conversation{store: c.store, profile: c.profile, row: c.row, generation: c.generation, revision: c.revision, ordinal: c.ordinal, tools: map[string]int{}, textIndex: -1, staging: true, launchContext: c.launchContext, injected: c.injected, chosenModel: c.chosenModel, chosenEffort: c.chosenEffort, listed: &taskList{}}
	needsLoad := importing || c.uncertain || c.store == nil || (oldClient != nil && oldClient.Err() != nil)
	c.mu.Unlock()
	h.mu.Unlock()
	defer h.jobs.Done()
	defer func() {
		opCancel()
		h.mu.Lock()
		h.opening = false
		c.mu.Lock()
		c.busy = false
		c.opCancel = nil
		c.opDone = nil
		c.mu.Unlock()
		h.mu.Unlock()
		close(opDone)
	}()
	if oldClient != nil {
		if err := oldClient.Close(); err != nil {
			return session.Session{}, err
		}
	}
	identityPath := h.identityPath(stage.row.ID)
	if err := publishIdentityFor(identityPath, conversationID, string(h.assistant())); err != nil {
		return session.Session{}, err
	}
	importedIdentityKept := false
	defer func() {
		if importing && !importedIdentityKept && identityPath != "" {
			_ = os.Remove(identityPath)
		}
	}()
	// The relay lock serializes update delivery and publication. readLoop owns
	// callbacks; it never calls a client method or waits on an RPC from a callback.
	var relay sync.Mutex
	target := stage
	client, err := antigravityprocess.Start(h.ctx, antigravityprocess.Options{Assistant: h.assistant(), OnWire: h.wireObserver(stage.row.ID), SessionIdentityPath: identityPath, Executable: h.opts.Executable, Args: h.processArgs(stage.launchContext), AccountDir: h.opts.AccountDir, WorkingDir: cwd, SquadCapabilityPath: stage.launchContext.SquadCapabilityPath, MaxFrameBytes: MaxFrameBytes, CallTimeout: MaxCallTime, OnUpdate: func(ctx context.Context, raw json.RawMessage) error {
		relay.Lock()
		defer relay.Unlock()
		return target.update(ctx, raw)
	}, OnPermission: func(ctx context.Context, p *antigravityprocess.PermissionRequest) error {
		relay.Lock()
		current := target
		relay.Unlock()
		return current.requestPermission(ctx, p)
	}, OnBackgroundTasks: stage.listed.set})
	if err != nil {
		return session.Session{}, err
	}
	stopStage := context.AfterFunc(opCtx, func() { _ = client.Close() })
	defer stopStage()
	stage.mu.Lock()
	stage.client = client
	stage.mu.Unlock()
	keep := false
	defer func() {
		if !keep {
			_ = client.Close()
			if stage.store != nil && stage.generation != c.generation {
				_, _ = stage.store.db.Exec(`DELETE FROM entries WHERE id=? AND generation=?`, stage.row.ID, stage.generation)
			}
		}
	}()
	if _, err = client.Initialize(opCtx); err != nil {
		return session.Session{}, err
	}
	if _, err = client.AuthenticatePersonal(opCtx); err != nil {
		return session.Session{}, err
	}
	native := client
	if importing {
		title, err := findNativeIdentity(opCtx, native, cwd, conversationID)
		if err != nil {
			return session.Session{}, err
		}
		stage.mu.Lock()
		stage.row.Label = title
		stage.mu.Unlock()
	}
	needsLoad = needsLoad || !native.CanResume()
	stage.mu.Lock()
	if needsLoad {
		stage.generation = rand.Text()
		stage.revision = 0
		stage.ordinal = 0
	}
	stage.replaying = needsLoad
	stage.mu.Unlock()
	var metadata json.RawMessage
	if needsLoad {
		metadata, err = native.LoadSession(opCtx, conversationID)
	} else {
		metadata, err = native.ResumeSession(opCtx, conversationID)
	}
	if err != nil {
		return session.Session{}, err
	}
	// Public ACP restores its default mode, not the mode selected before the
	// worker stopped. Reapply only the explicit global full-approval policy.
	if client.AlwaysProceedConfigured() {
		if err := selectInitialMode(opCtx, client, metadata, h.opts.NewSessionMode); err != nil {
			return session.Session{}, err
		}
	}
	metadata = reapplyChoices(opCtx, client, metadata, stage.chosenModel, stage.chosenEffort)
	relay.Lock()
	defer relay.Unlock()
	stage.mu.Lock()
	defer stage.mu.Unlock()
	if stage.storeErr != nil {
		return session.Session{}, stage.storeErr
	}
	if err = stage.readMetadata(metadata, true); err != nil {
		return session.Session{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil || opCtx.Err() != nil {
		return session.Session{}, refusal("closed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping || (refuseHidden && c.hidden) || !stopStage() {
		return session.Session{}, refusal("closed")
	}
	stage.row.PID = client.PID()
	stage.autoNameAttempted = c.autoNameAttempted
	stage.row.Rungs.Thread = c.row.Rungs.Thread
	stage.row.State = session.StateIdle
	stage.row.Observation = session.Observation{ObservedAt: time.Now(), Provenance: "owned", Freshness: session.FreshnessCurrent}
	stage.hidden = false
	stage.uncertain = false
	stage.staging = false
	if err := stage.saveRestoredRow(needsLoad); err != nil {
		return session.Session{}, err
	}
	c.stopWatch()
	c.client = client
	c.launchContext = stage.launchContext
	c.injected = stage.injected
	c.entries = stage.entries
	c.tools = stage.tools
	c.omitted = stage.omitted
	c.bytes = stage.bytes
	c.row = stage.row
	c.generation = stage.generation
	c.revision = stage.revision
	c.ordinal = stage.ordinal
	c.hidden = false
	c.uncertain = false
	c.storeErr = nil
	c.model = stage.model
	c.models = stage.models
	c.effort = stage.effort
	c.efforts = stage.efforts
	c.structuredConfig = stage.structuredConfig
	c.context = stage.context
	c.contextKnown, c.listed = stage.contextKnown, stage.listed
	c.resetPromptProjection()
	if needsLoad {
		// A replay reports what the closed process last said; the new
		// process is not running any tool that never reported.
		if err := c.settleUnreportedTools(); err != nil {
			return session.Session{}, err
		}
	}
	if importing {
		h.rows[c.row.ID] = c
	}
	target = c
	keep = true
	importedIdentityKept = true
	return c.row, nil
}

func (c *conversation) saveRestoredRow(needsLoad bool) error {
	if c.store == nil {
		return nil
	}
	tx, err := c.store.db.Begin()
	if err != nil {
		return refusal("history_unavailable")
	}
	defer tx.Rollback()
	if err = c.saveRow(tx); err == nil && needsLoad {
		_, err = tx.Exec(`DELETE FROM entries WHERE id=? AND generation<>?`, c.row.ID, c.generation)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return refusal("history_unavailable")
	}
	return nil
}

func findNativeIdentity(ctx context.Context, client *antigravityprocess.Client, cwd, id string) (string, error) {
	// The whole pagination operation shares the existing RPC deadline; fast
	// pages cannot turn discovery into an open-ended sequence of calls.
	ctx, cancel := context.WithTimeout(ctx, MaxCallTime)
	defer cancel()
	cursor := ""
	for {
		raw, err := client.ListSessions(ctx, cursor)
		if err != nil {
			return "", err
		}
		title, next, found, err := verifyNativeIdentity(raw, cwd, id)
		if err != nil {
			return "", err
		}
		if found {
			return title, nil
		}
		if next == "" {
			return "", refusal("native_identity_not_found")
		}
		if next == cursor {
			return "", refusal("native_history_incomplete")
		}
		cursor = next
	}
}

func verifyNativeIdentity(raw json.RawMessage, cwd, id string) (string, string, bool, error) {
	var page struct {
		Sessions []struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
			Title     string `json:"title"`
		} `json:"sessions"`
		NextCursor string `json:"nextCursor"`
	}
	if json.Unmarshal(raw, &page) != nil || page.Sessions == nil {
		return "", "", false, refusal("invalid_native_list")
	}
	found := false
	title := ""
	for _, row := range page.Sessions {
		if row.SessionID != id {
			continue
		}
		if found || !filepath.IsAbs(row.CWD) || filepath.Clean(row.CWD) != cwd {
			return "", "", false, refusal("native_identity_unverified")
		}
		found = true
		title = row.Title
	}
	return title, page.NextCursor, found, nil
}

func (c *conversation) project(u antigravityacp.SessionUpdate) (err error) {
	defer func() {
		if err != nil && !c.staging {
			c.uncertain = true
			c.row.State = session.StateUnknown
			_ = c.saveState()
		}
	}()
	if c.storeErr != nil {
		return c.storeErr
	}
	if u.Context != nil {
		c.context = *u.Context
		c.contextKnown = true
		return nil
	}
	if u.Tool != nil {
		d := u.Tool
		ordinal, e, err := c.readEntry(0, d.ToolCallID)
		if err != nil {
			return err
		}
		if ordinal == 0 {
			c.ordinal++
			ordinal = c.ordinal
			e = contract.TranscriptEntry{Role: "tool", Activity: &contract.TranscriptActivity{Kind: "called", DurationMs: -1, Actions: []contract.TranscriptAction{}}}
			if !c.replaying {
				e.At = time.Now().Unix()
			}
		}
		applyToolDelta(&e, d)
		c.textOrdinal = 0
		c.textRole = ""
		c.changed()
		return c.saveEntry(ordinal, d.ToolCallID, e)
	}
	if u.Kind != "agent_message_chunk" && u.Kind != "user_message_chunk" {
		return nil
	}
	// Live prompts already have a local acceptance echo. Only load's isolated
	// replay projection accepts native user chunks; no text/hash deduplication.
	if u.Kind == "user_message_chunk" && !c.replaying {
		return nil
	}
	if u.Text == "" {
		return nil
	}
	role := "assistant"
	if u.Kind == "user_message_chunk" {
		role = "user"
	}
	ordinal := c.textOrdinal
	e := contract.TranscriptEntry{Role: role}
	if !c.replaying {
		e.At = time.Now().Unix()
	}
	if ordinal != 0 && c.textRole == role {
		var err error
		ordinal, e, err = c.readEntry(ordinal, "")
		if err != nil {
			return err
		}
	} else {
		ordinal = 0
	}
	if ordinal == 0 {
		c.ordinal++
		ordinal = c.ordinal
	}
	e.Text += u.Text
	if role == "assistant" && c.row.Assistant != session.AssistantGrok {
		var found bool
		e.Text, found = stripTurnEnd(e.Text)
		c.noteTurnEnd(found, u.Text)
	}
	// A long streamed message spans stable adjacent ordinals so every byte is
	// still pageable. The page budget never becomes a disk-retention policy.
	for {
		e.ID = c.entryID(ordinal)
		raw, _ := json.Marshal(e)
		if len(raw)+2 <= MaxViewBytes {
			c.textOrdinal = ordinal
			c.textRole = role
			c.changed()
			if role == "assistant" {
				c.notePromptReply(ordinal)
			}
			return c.saveEntry(ordinal, "", e)
		}
		lo, hi := 0, len(e.Text)
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			part := e
			part.Text = e.Text[:mid]
			raw, _ := json.Marshal(part)
			if len(raw)+2 <= MaxViewBytes {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		for lo > 0 && lo < len(e.Text) && !utf8.RuneStart(e.Text[lo]) {
			lo--
		}
		if lo == 0 {
			return refusal("view_too_large")
		}
		rest := e.Text[lo:]
		e.Text = e.Text[:lo]
		c.changed()
		if err := c.saveEntry(ordinal, "", e); err != nil {
			return err
		}
		c.ordinal++
		ordinal = c.ordinal
		e.Text = rest
	}
}

func applyToolDelta(e *contract.TranscriptEntry, d *antigravityacp.ToolCallDelta) {
	e.Activity.ToolCallID = d.ToolCallID
	if d.AgentID != "" {
		e.Activity.AgentID = d.AgentID
	}
	if d.Title != nil {
		e.Text = *d.Title
		e.Activity.Title = *d.Title
	}
	if d.Kind != nil {
		e.Tool = *d.Kind
	}
	if d.Status != nil {
		e.Activity.Status = *d.Status
		if *d.Status == "in_progress" {
			e.Activity.Status = "inProgress"
		}
	}
	if d.Locations != nil {
		e.Activity.Actions = []contract.TranscriptAction{}
		for _, v := range *d.Locations {
			a := contract.TranscriptAction{Kind: "read", Path: v.Path}
			if e.Tool == "search" {
				a.Kind = "search"
			}
			if v.Line != nil && *v.Line < math.MaxInt64 {
				a.Line = *v.Line + 1
			}
			e.Activity.Actions = append(e.Activity.Actions, a)
		}
	}
	if input := d.Input; input != nil {
		genericTitle := e.Activity.Title == "" || strings.HasPrefix(e.Activity.Title, "Running ") || strings.HasPrefix(e.Activity.Title, "Run ")
		if input.Command != "" && genericTitle {
			e.Activity.Title, e.Text = input.Command, input.Command
		}
		if input.Summary != "" && genericTitle {
			e.Activity.Title, e.Text = input.Summary, input.Summary
		}
		if input.Path != "" && len(e.Activity.Actions) == 0 {
			e.Activity.Actions = []contract.TranscriptAction{{Kind: "read", Path: input.Path}}
		}
		if input.Query != "" && len(e.Activity.Actions) == 0 {
			e.Activity.Actions = []contract.TranscriptAction{{Kind: "search", Query: input.Query}}
		}
		for i := range e.Activity.Actions {
			a := &e.Activity.Actions[i]
			if e.Tool == "search" {
				a.Kind = "search"
				if input.Query != "" {
					a.Query = input.Query
				}
			}
			if input.Path == "" || a.Path == input.Path {
				if input.StartLine != nil {
					a.Line = *input.StartLine
				}
				if input.EndLine != nil {
					a.EndLine = *input.EndLine
				}
			}
		}
		if input.Delegates != nil {
			e.Activity.Delegates = []contract.TranscriptDelegate{}
			for _, v := range input.Delegates {
				e.Activity.Delegates = append(e.Activity.Delegates, contract.TranscriptDelegate{Name: v.Name, Model: v.Model})
			}
		}
	}
	if d.Output != nil {
		e.Activity.Result = *d.Output
		e.Activity.ResultKnown = true
	}
	if d.Content != nil {
		parts := []string{}
		changes := []contract.TranscriptFileChange{}
		for _, v := range *d.Content {
			if v.Content != nil && v.Content.Text != nil {
				parts = append(parts, *v.Content.Text)
			}
			if v.Content != nil && v.Content.Resource != nil && v.Content.Resource.Text != nil {
				parts = append(parts, *v.Content.Resource.Text)
			}
			if v.Content != nil && v.Content.URI != nil {
				parts = append(parts, *v.Content.URI)
			}
			if v.TerminalID != nil {
				parts = append(parts, *v.TerminalID)
			}
			if v.Type == "diff" && v.Path != nil && v.NewText != nil {
				kind := "update"
				if v.OldText == nil {
					kind = "add"
				}
				changes = append(changes, contract.TranscriptFileChange{Kind: kind, Path: *v.Path, Content: *v.NewText})
			}
		}
		// rawOutput can include exit codes and other fields absent from the
		// renderable projection. Keep that complete native result when supplied.
		// Empty/unsupported content never erases a previously retained result.
		if len(parts) > 0 && d.Output == nil {
			e.Activity.Result = strings.Join(parts, "\n")
			e.Activity.ResultKnown = true
		}
		e.FileChanges = changes
	}
}
