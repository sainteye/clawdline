package orchestratorhttp

import (
	"context"

	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/whisper"
)

// SettingsPort reads the daemon settings used at broker admission and launch.
type SettingsPort struct {
	StateDir string
}

func (p SettingsPort) Terminal() projects.TerminalChoice {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return projects.TerminalAuto
	}
	choice, _ := values.String("terminal")
	return projects.ParseTerminalChoice(choice)
}

func (SettingsPort) SupportsPolicy() bool { return true }

func (p SettingsPort) Policy() (string, string) {
	return dispatchPolicy(p.StateDir)
}

func (SettingsPort) ClaudeSetsLanguage() bool {
	return claudeSetsLanguage()
}

func (p SettingsPort) ChildLinger() (time.Duration, bool) {
	return brokerChildLinger(p.StateDir), true
}

func (p SettingsPort) AutoCompactWindow() int64 {
	return AutoCompactWindow(p.StateDir)
}

func (p SettingsPort) DefaultModel(assistant string) string {
	return brokerDefaultModel(p.StateDir, assistant)
}

func (p SettingsPort) DefaultReasoningEffort(assistant string) string {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return ""
	}
	return nextconfig.DefaultEffort(values, assistant)
}

func (p SettingsPort) LanguageSetting() string {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return ""
	}
	language, _ := values.String("language")
	return language
}

func (p SettingsPort) ProductLanguage() string {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return "en"
	}
	return nextconfig.ProductLanguage(values)
}

func (SettingsPort) MachineLanguages(ctx context.Context) []string {
	answers := (whisper.Machine{}).Languages(ctx)
	out := make([]string, 0, len(answers))
	for _, a := range answers {
		out = append(out, a.Tag)
	}
	return out
}

func (p SettingsPort) DispatchPermission() (string, error) {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return "", err
	}
	return values.DispatchPermission(), nil
}

func (p SettingsPort) BotWorkContinuationEnabled() bool {
	values, err := nextconfig.Open(p.StateDir).Read()
	if err != nil {
		return false
	}
	enabled, configured := values.Bool("bot_work_continuation")
	return !configured || enabled
}

// ProcessPort supplies process start evidence to the broker.
type ProcessPort struct{}

func (ProcessPort) Gone(pid int) (gone, known bool) { return sqlitedb.ProcessGone(pid) }

func (ProcessPort) SupportsStart() bool     { return true }
func (ProcessPort) Start(pid int) time.Time { return ownrecords.ProcessStart(pid) }
func (ProcessPort) SupportsCWDs() bool      { return false }
func (ProcessPort) CWDs(context.Context) ([]string, error) {
	return nil, nil
}
func (ProcessPort) SupportsUses() bool { return false }
func (ProcessPort) Uses(context.Context, string) string {
	return ""
}
