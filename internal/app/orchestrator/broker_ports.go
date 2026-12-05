package orchestrator

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/domain/session"
)

var (
	errTerminalPortUnavailable   = errors.New("broker terminal port does not support requested operation")
	errOwnedChildPortUnavailable = errors.New("broker owned-child port does not support requested operation")
)

// TerminalOp names an optional capability on TerminalPort so callers can check
// whether a host supports an operation before attempting it (matching the
// prior nil-callback semantics for partial test doubles).
type TerminalOp uint8

const (
	TerminalOpType TerminalOp = iota + 1
	TerminalOpTypeBoundWork
	TerminalOpSubmitHeld
	TerminalOpTypePrepared
	TerminalOpScreen
)

// TerminalPort encapsulates all terminal input/screen interactions the broker
// performs through the daemon's terminal lanes and live readings.
type TerminalPort interface {
	Supports(op TerminalOp) bool
	Type(ctx context.Context, terminalID, text string) error
	TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error
	SubmitHeld(ctx context.Context, terminalID, typed string) error
	TypePrepared(ctx context.Context, terminalID, text string, prepare Prepare) error
	StashRebound() bool
	Choosing(ctx context.Context, terminalID string) bool
	Screen(ctx context.Context, terminalID string) (string, bool)
}

// TerminalPortFuncs adapts function callbacks to TerminalPort for tests and
// lightweight callers. Any nil callback reports Supports(op) == false and fails
// closed when invoked.
type TerminalPortFuncs struct {
	OnType          func(ctx context.Context, terminalID, text string) error
	OnTypeBoundWork func(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error
	OnSubmitHeld    func(ctx context.Context, terminalID, typed string) error
	OnTypePrepared  func(ctx context.Context, terminalID, text string, prepare Prepare) error
	OnStashRebound  func() bool
	OnChoosing      func(ctx context.Context, terminalID string) bool
	OnScreen        func(ctx context.Context, terminalID string) (string, bool)
}

func (f TerminalPortFuncs) Supports(op TerminalOp) bool {
	switch op {
	case TerminalOpType:
		return f.OnType != nil
	case TerminalOpTypeBoundWork:
		return f.OnTypeBoundWork != nil
	case TerminalOpSubmitHeld:
		return f.OnSubmitHeld != nil
	case TerminalOpTypePrepared:
		return f.OnTypePrepared != nil
	case TerminalOpScreen:
		return f.OnScreen != nil
	default:
		return false
	}
}

func (f TerminalPortFuncs) Type(ctx context.Context, terminalID, text string) error {
	if f.OnType == nil {
		return errTerminalPortUnavailable
	}
	return f.OnType(ctx, terminalID, text)
}

func (f TerminalPortFuncs) TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
	if f.OnTypeBoundWork == nil {
		return errTerminalPortUnavailable
	}
	return f.OnTypeBoundWork(ctx, target, text, before)
}

func (f TerminalPortFuncs) SubmitHeld(ctx context.Context, terminalID, typed string) error {
	if f.OnSubmitHeld == nil {
		return errTerminalPortUnavailable
	}
	return f.OnSubmitHeld(ctx, terminalID, typed)
}

func (f TerminalPortFuncs) TypePrepared(ctx context.Context, terminalID, text string, prepare Prepare) error {
	if f.OnTypePrepared == nil {
		return errTerminalPortUnavailable
	}
	return f.OnTypePrepared(ctx, terminalID, text, prepare)
}

func (f TerminalPortFuncs) StashRebound() bool {
	if f.OnStashRebound == nil {
		return false
	}
	return f.OnStashRebound()
}

func (f TerminalPortFuncs) Choosing(ctx context.Context, terminalID string) bool {
	if f.OnChoosing == nil {
		return false
	}
	return f.OnChoosing(ctx, terminalID)
}

func (f TerminalPortFuncs) Screen(ctx context.Context, terminalID string) (string, bool) {
	if f.OnScreen == nil {
		return "", false
	}
	return f.OnScreen(ctx, terminalID)
}

// OwnedChildOp names an optional capability on OwnedChildPort.
type OwnedChildOp uint8

const (
	OwnedChildOpOpenChild OwnedChildOp = iota + 1
	OwnedChildOpOpenSession
	OwnedChildOpOpenSessionFor
	OwnedChildOpCloseChild
)

// OwnedChildPort manages protocol-owned assistant sessions and child lifecycles
// (such as Antigravity and Grok) on behalf of the broker.
type OwnedChildPort interface {
	Supports(op OwnedChildOp) bool
	Available(ctx context.Context) bool
	ProviderAvailable(ctx context.Context, assistant string) bool
	OpenChild(ctx context.Context, r Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (OwnedChild, error)
	OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error)
	OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error)
	CloseChild(ctx context.Context, pane, nativeID, cwd string) error
}

// OwnedChildPortFuncs adapts function callbacks to OwnedChildPort for tests.
type OwnedChildPortFuncs struct {
	OnAvailable         func(context.Context) bool
	OnProviderAvailable func(context.Context, string) bool
	OnOpenChild         func(context.Context, Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (OwnedChild, error)
	OnOpenSession       func(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error)
	OnOpenSessionFor    func(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error)
	OnCloseChild        func(ctx context.Context, pane, nativeID, cwd string) error
}

func (f OwnedChildPortFuncs) Supports(op OwnedChildOp) bool {
	switch op {
	case OwnedChildOpOpenChild:
		return f.OnOpenChild != nil
	case OwnedChildOpOpenSession:
		return f.OnOpenSession != nil
	case OwnedChildOpOpenSessionFor:
		return f.OnOpenSessionFor != nil
	case OwnedChildOpCloseChild:
		return f.OnCloseChild != nil
	default:
		return false
	}
}

func (f OwnedChildPortFuncs) Available(ctx context.Context) bool {
	return f.OnAvailable != nil && f.OnOpenChild != nil && f.OnAvailable(ctx)
}

func (f OwnedChildPortFuncs) ProviderAvailable(ctx context.Context, assistant string) bool {
	return f.OnProviderAvailable != nil && f.OnOpenChild != nil && f.OnProviderAvailable(ctx, assistant)
}

func (f OwnedChildPortFuncs) OpenChild(ctx context.Context, r Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (OwnedChild, error) {
	if f.OnOpenChild == nil {
		return OwnedChild{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenChild(ctx, r, cwd, launchID, files, workflow)
}

func (f OwnedChildPortFuncs) OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
	if f.OnOpenSession == nil {
		return session.Session{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenSession(ctx, cwd, name, model, persona, addDirs)
}

func (f OwnedChildPortFuncs) OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
	if f.OnOpenSessionFor == nil {
		return session.Session{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenSessionFor(ctx, cwd, name, model, persona, addDirs, assistant)
}

func (f OwnedChildPortFuncs) CloseChild(ctx context.Context, pane, nativeID, cwd string) error {
	if f.OnCloseChild == nil {
		return errOwnedChildPortUnavailable
	}
	return f.OnCloseChild(ctx, pane, nativeID, cwd)
}

// LaunchPort provides project-level launch preparation: Claude workspace trust,
// shared memory text, integration instructions, and workflow preparation.
type LaunchPort interface {
	TrustClaudeProject(dir string) error
	Memory(dir string) string
	IntegrationInstructions(ctx context.Context, root string) (string, error)
	SupportsWorkflow() bool
	PrepareWorkflow(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error)
}

// LaunchPortFuncs adapts function callbacks to LaunchPort for tests.
type LaunchPortFuncs struct {
	OnTrustClaudeProject         func(dir string) error
	OnMemory                     func(dir string) string
	OnIntegrationInstructions    func(ctx context.Context, root string) (string, error)
	OnPrepareWorkflow            func(ctx context.Context, root, model, parent string) (workflowlaunch.Prepared, error)
	OnPrepareWorkflowForAudience func(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error)
}

func (f LaunchPortFuncs) TrustClaudeProject(dir string) error {
	if f.OnTrustClaudeProject == nil {
		return nil
	}
	return f.OnTrustClaudeProject(dir)
}

func (f LaunchPortFuncs) Memory(dir string) string {
	if f.OnMemory == nil {
		return ""
	}
	return f.OnMemory(dir)
}

func (f LaunchPortFuncs) IntegrationInstructions(ctx context.Context, root string) (string, error) {
	if f.OnIntegrationInstructions == nil {
		return "", nil
	}
	return f.OnIntegrationInstructions(ctx, root)
}

func (f LaunchPortFuncs) SupportsWorkflow() bool {
	return f.OnPrepareWorkflowForAudience != nil || f.OnPrepareWorkflow != nil
}

func (f LaunchPortFuncs) PrepareWorkflow(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	if f.OnPrepareWorkflowForAudience != nil {
		return f.OnPrepareWorkflowForAudience(ctx, root, model, parent, audience)
	}
	if f.OnPrepareWorkflow != nil {
		return f.OnPrepareWorkflow(ctx, root, model, parent)
	}
	return workflowlaunch.Prepared{}, nil
}

// Nil-safe broker accessors over TerminalIO, OwnedChildren, and Launch.

func (b *Broker) canType() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpType)
}

func (b *Broker) canTypeBoundWork() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpTypeBoundWork)
}

func (b *Broker) canSubmitHeld() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpSubmitHeld)
}

func (b *Broker) canTypePrepared() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpTypePrepared)
}

func (b *Broker) canReadScreen() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpScreen)
}

func (b *Broker) isChoosing(ctx context.Context, terminalID string) bool {
	return b.TerminalIO != nil && b.TerminalIO.Choosing(ctx, terminalID)
}

func (b *Broker) stashRebound() bool {
	return b.TerminalIO != nil && b.TerminalIO.StashRebound()
}

func (b *Broker) captureScreen(ctx context.Context, terminalID string) (string, bool) {
	if !b.canReadScreen() {
		return "", false
	}
	return b.TerminalIO.Screen(ctx, terminalID)
}

func (b *Broker) canOpenOwnedChild() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenChild)
}

func (b *Broker) canOpenOwnedSession() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenSession)
}

func (b *Broker) canOpenOwnedSessionFor() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenSessionFor)
}

func (b *Broker) canCloseOwnedChild() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpCloseChild)
}

func (b *Broker) supportsWorkflow() bool {
	return b.Launch != nil && b.Launch.SupportsWorkflow()
}

func (b *Broker) trustClaudeProject(dir string) error {
	if b.Launch == nil {
		return nil
	}
	return b.Launch.TrustClaudeProject(dir)
}
