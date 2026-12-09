package orchestrator

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/whisper"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func testSettingsFromDir(dir string) *brokerstate.SettingsPolicyPortFuncs {
	return &brokerstate.SettingsPolicyPortFuncs{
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

func testProcessPort() *brokerstate.ProcessPortFuncs {
	return &brokerstate.ProcessPortFuncs{
		OnGone:  sqlitedb.ProcessGone,
		OnStart: func(pid int) time.Time { return ownrecords.ProcessStart(pid) },
	}
}

func (b *Broker) testSquad() *brokerstate.SquadPortFuncs {
	if f, ok := b.Dispatch.Squad.(*brokerstate.SquadPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.SquadPortFuncs{SquadLaunchFiles: squadfiles.Publisher{}}
	b.Dispatch.Squad = f
	return f
}

func (b *Broker) testNotifications() *brokerstate.NotificationPortFuncs {
	if f, ok := b.Ledger.Outbox.Notifications.(*brokerstate.NotificationPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.NotificationPortFuncs{}
	b.Ledger.Outbox.Notifications = f
	return f
}

func (b *Broker) testSessions() *brokerstate.SessionObserverPortFuncs {
	if f, ok := b.Host.Sessions.(*brokerstate.SessionObserverPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.SessionObserverPortFuncs{}
	b.Host.Sessions = f
	return f
}

func (b *Broker) testSettings() *brokerstate.SettingsPolicyPortFuncs {
	if f, ok := b.Host.Settings.(*brokerstate.SettingsPolicyPortFuncs); ok && f != nil {
		return f
	}
	var f *brokerstate.SettingsPolicyPortFuncs
	if b.Ledger.Dir != "" {
		f = testSettingsFromDir(b.Ledger.Dir)
	} else {
		f = &brokerstate.SettingsPolicyPortFuncs{}
	}
	b.Host.Settings = f
	return f
}

func (b *Broker) testProcesses() *brokerstate.ProcessPortFuncs {
	if f, ok := b.Host.Processes.(*brokerstate.ProcessPortFuncs); ok && f != nil {
		return f
	}
	f := testProcessPort()
	b.Host.Processes = f
	return f
}
