package http

import (
	"context"
	"database/sql"
	"io"
	"net/http"

	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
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
