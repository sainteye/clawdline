package daemon

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	"github.com/sainteye/clawdline/internal/adapters/botconnectorvault"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type botExtensionsAdapter struct{}

func newBotExtensionsAdapter() httptransport.BotExtensionsPort { return botExtensionsAdapter{} }

func (botExtensionsAdapter) Build(db *sql.DB, stateDir, account, machine string, skills func(context.Context) ([]squad.Skill, error)) app.ExtensionInventory {
	inv := botcapabilities.Inventory{State: stateDir, Skills: skills}
	return botconnectorvault.AttachInventory(inv, db, account, machine)
}

func (botExtensionsAdapter) AttachCredentials(existing app.ExtensionInventory, db *sql.DB, account, machine string) app.ExtensionInventory {
	if inv, ok := existing.(botcapabilities.Inventory); ok {
		return botconnectorvault.AttachInventory(inv, db, account, machine)
	}
	return existing
}
