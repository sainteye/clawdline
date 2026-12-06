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

// RoutineWebhookPort verifies and reads incoming routine webhook deliveries
// without internal/transport/http importing internal/adapters/projectassistantwebhook.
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
