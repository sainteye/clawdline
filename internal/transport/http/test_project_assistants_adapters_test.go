package http

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	"github.com/sainteye/clawdline/internal/adapters/botconnectorvault"
	"github.com/sainteye/clawdline/internal/adapters/botloginprofiles"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// testProjectAssistantOptions wires the exact production project-assistant
// adapters into unit tests that construct *Server via httptransport.New directly.
func testProjectAssistantOptions() []Option {
	return []Option{
		WithRoutineWebhook(projectassistantwebhook.RoutinePort{}),
		WithBotExtensions(testBotExtensionsAdapter{}),
		WithBotLoginProfiles(func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error) {
			return botloginprofiles.New(ctx, db, stateDir, account, machine, projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv})
		}),
	}
}

type testBotExtensionsAdapter struct{}

func (testBotExtensionsAdapter) Build(db *sql.DB, stateDir, account, machine string, skills func(context.Context) ([]squad.Skill, error)) app.ExtensionInventory {
	return botconnectorvault.AttachInventory(botcapabilities.Inventory{State: stateDir, Skills: skills}, db, account, machine)
}

func (testBotExtensionsAdapter) AttachCredentials(existing app.ExtensionInventory, db *sql.DB, account, machine string) app.ExtensionInventory {
	if inv, ok := existing.(botcapabilities.Inventory); ok {
		return botconnectorvault.AttachInventory(inv, db, account, machine)
	}
	return existing
}
