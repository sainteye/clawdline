// Package voicecopilot serves dictation, Whisper setup, and voice copilot.
package voicecopilot

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/copilot"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Options selects the module's state directory.
type Options struct {
	StateDir string
}

// Runtime connects the module to the daemon's shared store and read services.
type Runtime struct {
	Store              *store.Store
	Sessions           http.HandlerFunc
	Transcript         http.HandlerFunc
	FindSession        func(context.Context, string) (session.Session, error)
	FindSessionForRead func(context.Context, string) (session.Session, error)
	TaskRecord         func(context.Context, string) (orchestrator.Record, error)
	TodoConversation   func(context.Context, string) (string, error)
	WorkSystem         func() *app.WorkSystemV2
	Recaps             SessionRecaps
	ProjectPaths       func(limit int) []string
	GitHubConnection   func() *githubissues.Connection
}

// SessionRecaps reads the daemon's shared book of forked Session recaps.
type SessionRecaps interface {
	On() bool
	Now(context.Context, session.Session) (*contract.SessionRecap, bool, error)
}

// Service owns the voice HTTP routes and their question and planning state.
type Service struct {
	stateDir string
	runtime  Runtime

	questionAnalysis copilotQuestionBook
	voiceWorkState
}

type voiceWorkState struct {
	// All planning state is guarded by voiceWorkMu.
	voiceWorkMu        sync.Mutex
	voiceWorkWake      uint64
	voiceWorkSessions  []copilotDecisionSession
	voiceWorkContracts json.RawMessage
	voiceWorkRunning   bool
	voiceWorkContext   context.Context
}

// New constructs a standalone voice module.
func New(opts Options) *Service {
	return &Service{stateDir: opts.StateDir}
}

// BindRuntime attaches shared daemon dependencies before serving requests.
func (s *Service) BindRuntime(runtime Runtime) {
	s.runtime = runtime
}

func (s *Service) settingsFile() *nextconfig.File {
	return httptransport.SettingsFile(s.stateDir)
}

func (s *Service) productLanguage() string { return httptransport.ProductLanguage(s.stateDir) }

// SessionRecapMode reads the current Copilot setting for the shared recap book.
func (s *Service) SessionRecapMode() string {
	settings, err := s.readCopilot()
	if err != nil {
		return copilot.RecapOff
	}
	return settings.Effective().SessionRecaps
}
