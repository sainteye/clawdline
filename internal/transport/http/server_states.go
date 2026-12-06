package http

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// voiceWorkState encapsulates the asynchronous voice-work batch execution state.
// Lock boundary: all fields are guarded by voiceWorkMu.
type voiceWorkState struct {
	voiceWorkMu        sync.Mutex
	voiceWorkWake      uint64
	voiceWorkSessions  []copilotDecisionSession
	voiceWorkContracts json.RawMessage
	voiceWorkRunning   bool
	voiceWorkContext   context.Context
}

// browserState encapsulates the Clawdline browser bridge, profile registry, and
// test-Chrome extension relaunch tracking.
// Lock boundary: all fields are guarded by browserMu.
type browserState struct {
	browserMu       sync.Mutex
	browserBridge   *browserbridge.Bridge
	browserProfiles *browserbridge.Profiles
	// browserRelaunched is the extension version the test Chrome was last
	// relaunched for (browser_upkeep.go); guarded by browserMu.
	browserRelaunched string
}

// intentState encapsulates planner/smart-title/persona-suggestion seams and
// intent admission serialization.
// Lock boundary: intentQueued is guarded by intentMu; active planner runs are
// serialized by intentRun.
type intentState struct {
	// planIntent is the paid model seam behind /v1/intents. Tests replace it
	// with a deterministic draft and never spend an account's quota.
	planIntent func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error)
	// nameSession is the paid model seam behind /v1/sessions/{id}/smart-title.
	// firstSessionRequest is the record-reading seam before it. Tests replace
	// both, so verification never consumes an assistant account's quota.
	nameSession func(context.Context, string, string) (string, error)
	// suggestPersona is the paid model seam behind the explicit Board button.
	// Tests replace it, so verification never consumes an assistant account.
	suggestPersona      func(context.Context, planner.PersonaRequest, string) (planner.PersonaSuggestion, error)
	draftRole           func(context.Context, string, string) (planner.RoleDraft, error)
	firstSessionRequest func(session.Session) (string, error)
	sessionTailRead     func(session.Session) (transcript.Page, error)
	intentContext       func(context.Context) ([]planner.Place, []string)
	intentMu            sync.Mutex
	intentRun           sync.Mutex
	intentQueued        int
}
