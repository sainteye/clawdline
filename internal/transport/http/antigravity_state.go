package http

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravitylaunch"
	"github.com/sainteye/clawdline/internal/adapters/antigravityproject"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
)

// antigravityState groups the daemon's Antigravity and Grok owned-session
// runtime fields, atomic handles, and mutexes under one embedded struct on
// Server so their lock boundaries stay explicit instead of scattered across
// unrelated HTTP server fields.
//
// Lock discipline:
//   - antigravityProjectMu guards StartAntigravityProjectConsent.
//   - antigravityRuntimeMu guards StartAntigravity bridge lifecycle.
//   - antigravityLaunchMu guards StartAntigravityLaunchStore lifecycle.
//   - antigravityOwnedMu guards StartAntigravityOwnedSessions and Grok owned
//     session host initialization/shutdown.
//
// None of these four mutexes are acquired while holding another.
type antigravityState struct {
	antigravityProjectMu      sync.Mutex
	antigravityProjectOwner   atomic.Pointer[antigravityproject.Manager]
	antigravityPolicyInputs   atomic.Pointer[antigravityPolicyInputs]
	antigravityRuntimeMu      sync.Mutex
	antigravityRuntimeStarted bool
	antigravityInstallation   func(context.Context) antigravity.Installation
	antigravityBridge         atomic.Pointer[antigravity.Bridge]
	antigravityLaunchStore    atomic.Pointer[antigravitylaunch.Store]
	antigravityLaunchMu       sync.Mutex
	antigravityOwnedMu        sync.Mutex
	antigravityOwnedCtx       context.Context
	antigravityOwnedCancel    context.CancelFunc
	antigravityOwnedAuto      bool
	antigravitySessions       atomic.Pointer[antigravitysession.Host]
	grokSessions              atomic.Pointer[antigravitysession.Host]
}
