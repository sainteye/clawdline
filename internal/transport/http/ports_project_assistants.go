package http

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"database/sql"
	"io"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	appnet "github.com/sainteye/clawdline/internal/app/botnetwork"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	botwire "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

const (
	// RoutineWebhookBodyField is the pa.Failure.Field returned by RoutineWebhookPort.ReadBody
	// when the raw request body exceeds the registered byte limit (maps to HTTP 413 webhook_too_large).
	RoutineWebhookBodyField = "routine_webhook_body"
	// RoutineWebhookLimitsField is the pa.Failure.Field returned when webhook limits are invalid
	// (maps to HTTP 500 webhook_limits_invalid).
	RoutineWebhookLimitsField = "routine_webhook_limits"
	// RoutineWebhookUnwiredField is the pa.Failure.Field used when the server has no
	// RoutineWebhookPort configured (maps to HTTP 500 webhook_unavailable).
	RoutineWebhookUnwiredField = "routine_webhook_unwired"
)

// RoutineWebhookPort verifies and reads incoming routine webhook deliveries
// without internal/transport/http importing internal/adapters/projectassistantwebhook.
// ReadBody must preserve the raw request bytes intact for HMAC verification and
// enforce the registered body-size bound, returning a *pa.Failure with
// RoutineWebhookBodyField on overflow or RoutineWebhookLimitsField on invalid limits.
type RoutineWebhookPort interface {
	ReadBody(r io.Reader) ([]byte, error)
	Receive(secret string, headers http.Header, body []byte) (app.RoutineDelivery, error)
}

// BotExtensionsPort constructs the Bot extension inventory and attaches
// connector credential management without internal/transport/http importing
// internal/adapters/botcapabilities or internal/adapters/botconnectorvault.
type BotExtensionsPort interface {
	Build(db *sql.DB, stateDir, account, machine string, skills func(context.Context) ([]squad.Skill, error)) app.ExtensionInventory
	AttachCredentials(existing app.ExtensionInventory, db *sql.DB, account, machine string) app.ExtensionInventory
}

// BotLoginProfilesFactory constructs the Bot login profile registry without
// internal/transport/http importing internal/adapters/botloginprofiles.
type BotLoginProfilesFactory func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error)

// BotOrphanSweepReport summarizes orphan Bot runtime directories cleaned up
// during background upkeep.
type BotOrphanSweepReport struct {
	Removed        int
	KeptActive     int
	KeptGrace      int
	LegacyUnleased int
}

// BotACPPort supplies the installed ACP runtime provider, local rules,
// first-run login probe, orphan runtime cleanup, TCP probe occupancy, and
// MCP tool refusal observer hooks without internal/transport/http importing
// internal/adapters/projectassistantacp.
type BotACPPort interface {
	SweepOrphanRuntimeDirs(stateDir string, now time.Time) BotOrphanSweepReport
	SourceTCPReaders() int
	SupportsInstalledAdapters() bool
	FirstRunLoginStatus(ctx context.Context, shellEnv ports.BotShellEnvironment, agent pa.Agent) (string, error)
	InstalledProviderWithProfiles(stateDir string, profiles app.LoginProfiles, shellEnv ports.BotShellEnvironment) app.Provider
	LocalRules() app.RuleStore
	RegisterToolRefusalObserver(fn func(botID, tool, code, field string)) func()
}

// BotNetworkStore is the SQLite-backed Bot network repository and lease store.
type BotNetworkStore interface {
	appnet.Repository
	LeaseRevision(ctx context.Context) (revision int64, pending bool, err error)
	SaveLeaseRevision(ctx context.Context, revision int64, pending bool) error
}

// BotNetworkAuthority verifies peer keys and authority for Bot network traffic.
type BotNetworkAuthority interface {
	Private(ctx context.Context, id string) (*ecdh.PrivateKey, error)
	CheckBotAuthority(ctx context.Context, h botwire.BotHeader) error
	SyncConsent(ctx context.Context, id string) error
}

// BotNetworkRail carries Bot network frames over the authenticated Cloud socket.
type BotNetworkRail interface {
	appnet.Transport
	Ready() bool
	Run()
	Usage() (frames, pending int, refused int64)
}

// BotAssistantStore persists assistant-source receipts without exposing adapter types.
type BotAssistantStore interface {
	ClaimAssistant(ctx context.Context, call botwire.AssistantCall, principal botwire.VerifiedAssistant) (appnet.AssistantReceipt, bool, error)
	AssistantReceipt(ctx context.Context, call botwire.AssistantCall, principal botwire.VerifiedAssistant, id string) (appnet.AssistantReceipt, error)
	SaveAssistant(ctx context.Context, receipt appnet.AssistantReceipt) error
}

// BotAssistantSealedSource handles sealed assistant-source packets.
type BotAssistantSealedSource interface {
	Handle(ctx context.Context, packet string) (string, error)
}

// BotNetworkPort constructs Bot Cloud network and assistant-source adapters
// without internal/transport/http importing internal/adapters/botnetwork.
type BotNetworkPort interface {
	NewStore(ctx context.Context, db *sql.DB, machine string) (BotNetworkStore, error)
	NewAuthority(client *cloud.BotNetworkClient, st BotNetworkStore, pairs *peerstore.Store, signer ed25519.PrivateKey, current func(context.Context) error) (BotNetworkAuthority, error)
	NewCloudRail(ctx context.Context, socket *cloud.Transport, service *appnet.Service, st BotNetworkStore, signer ed25519.PrivateKey, account, machine string, current func(context.Context) error) (BotNetworkRail, error)
	NewAssistantStore(ctx context.Context, db *sql.DB, account, machine string) (BotAssistantStore, error)
	NewAssistantSealedSource(account, machine string, secret []byte, service *appnet.AssistantService) (BotAssistantSealedSource, error)
}

// UpdateCheckerPort checks the hosted BUILD.json fallback without
// internal/transport/http importing internal/adapters/updatecheck.
type UpdateCheckerPort interface {
	Refresh(ctx context.Context)
	Run(ctx context.Context)
	Status() contract.UpdateStatus
}

// UpdateCheckerFactory constructs an UpdateCheckerPort for a given web root.
type UpdateCheckerFactory func(webRoot string) UpdateCheckerPort
