package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func mountAntigravityFixture(s *Server) *antigravity.Service {
	if ag, ok := s.antigravityService().(*antigravity.Service); ok {
		return ag
	}
	ag := antigravity.New(s.cfg, s.settingsFile())
	ag.BindRuntime(antigravity.Runtime{
		Store: s.store, RegisteredProject: s.RegisteredProjectPath,
		Memory: s.memoryLaunchText, Title: s.automaticOwnedTitle, GeminiQuota: s.recordNativeGeminiQuota,
		Language: func(assistant string) string {
			if s.broker == nil {
				return ""
			}
			return s.broker.SessionLanguage(assistant)
		},
	})
	WithAntigravityService(ag)(s)
	WithCapacityArea("antigravity", ag.CapacityMeasures)(s)
	return ag
}

func (s *Server) startAntigravityFixture(ctx context.Context) (func(), error) {
	return mountAntigravityFixture(s).StartAntigravitySessions(ctx)
}

func (s *Server) setOwnedFixtureHost(assistant session.Assistant, host *antigravitysession.Host) {
	ag := mountAntigravityFixture(s)
	if !ag.CompareAndSwapOwnedHost(assistant, ag.OwnedHost(assistant), host) {
		panic("owned fixture host changed")
	}
}
