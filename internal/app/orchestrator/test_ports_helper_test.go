package orchestrator

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/whisper"
)

func testSettingsFromDir(dir string) *SettingsPolicyPortFuncs {
	return &SettingsPolicyPortFuncs{
		OnLanguageSetting: func() string {
			values, err := nextconfig.Open(dir).Read()
			if err != nil {
				return ""
			}
			language, _ := values.String("language")
			return language
		},
		OnProductLanguage: func() string {
			values, err := nextconfig.Open(dir).Read()
			if err != nil {
				return "en"
			}
			return nextconfig.ProductLanguage(values)
		},
		OnMachineLanguages: func(ctx context.Context) []string {
			answers := (whisper.Machine{}).Languages(ctx)
			out := make([]string, 0, len(answers))
			for _, a := range answers {
				out = append(out, a.Tag)
			}
			return out
		},
		OnDispatchPermission: func() (string, error) {
			values, err := nextconfig.Open(dir).Read()
			if err != nil {
				return "", err
			}
			return values.DispatchPermission(), nil
		},
		OnBotWorkContinuationEnabled: func() bool {
			values, err := nextconfig.Open(dir).Read()
			if err != nil {
				return false
			}
			enabled, configured := values.Bool("bot_work_continuation")
			return !configured || enabled
		},
	}
}

func testProcessPort() *ProcessPortFuncs {
	return &ProcessPortFuncs{
		OnGone:  sqlitedb.ProcessGone,
		OnStart: func(pid int) time.Time { return ownrecords.ProcessStart(pid) },
	}
}

func (b *Broker) testSquad() *SquadPortFuncs {
	if f, ok := b.Squad.(*SquadPortFuncs); ok && f != nil {
		return f
	}
	f := &SquadPortFuncs{SquadLaunchFiles: squadfiles.Publisher{}}
	b.Squad = f
	return f
}

func (b *Broker) testNotifications() *NotificationPortFuncs {
	if f, ok := b.Outbox.Notifications.(*NotificationPortFuncs); ok && f != nil {
		return f
	}
	f := &NotificationPortFuncs{}
	b.Outbox.Notifications = f
	return f
}

func (b *Broker) testSessions() *SessionObserverPortFuncs {
	if f, ok := b.Sessions.(*SessionObserverPortFuncs); ok && f != nil {
		return f
	}
	f := &SessionObserverPortFuncs{}
	b.Sessions = f
	return f
}

func (b *Broker) testSettings() *SettingsPolicyPortFuncs {
	if f, ok := b.Settings.(*SettingsPolicyPortFuncs); ok && f != nil {
		return f
	}
	var f *SettingsPolicyPortFuncs
	if b.Dir != "" {
		f = testSettingsFromDir(b.Dir)
	} else {
		f = &SettingsPolicyPortFuncs{}
	}
	b.Settings = f
	return f
}

func (b *Broker) testProcesses() *ProcessPortFuncs {
	if f, ok := b.Processes.(*ProcessPortFuncs); ok && f != nil {
		return f
	}
	f := testProcessPort()
	b.Processes = f
	return f
}
