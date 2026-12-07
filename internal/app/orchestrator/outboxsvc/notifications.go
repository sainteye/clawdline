package outboxsvc

import (
	"context"
	"errors"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var ErrNotificationPortUnavailable = errors.New("broker notification port does not support requested operation")

// PushDestination carries optional Bot routing metadata for a push delivery
// without coupling orchestrator to internal/adapters/push context helpers.
type PushDestination struct {
	Bot          string
	Conversation string
	Message      string
	Permission   string
	Quiet        bool
}

// NotificationPort encapsulates push delivery, push preference toggles, Bot
// reply language, and live Bot permission inspection.
type NotificationPort interface {
	SupportsPush() bool
	Send(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (sent, failed int, err error)
	NotifyEnabled() bool
	SupportsPushEnabled() bool
	PushEnabled(key string) bool
	BotReplyLanguage() (string, bool)
	SupportsBotPermission() bool
	BotPermission(ctx context.Context, key pa.BotKey, permissionID string) (pa.PermissionOffer, error)
}

func (s *Service[R]) CanPush() bool {
	return s.Notifications != nil && s.Notifications.SupportsPush()
}

func (s *Service[R]) SendPush(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (int, int, error) {
	if !s.CanPush() {
		return 0, 0, ErrNotificationPortUnavailable
	}
	return s.Notifications.Send(ctx, title, body, terminal, tag, dest)
}

func (s *Service[R]) NotifyEnabled() bool {
	if s.Notifications == nil {
		return true
	}
	return s.Notifications.NotifyEnabled()
}

func (s *Service[R]) PushEnabled(key string, fallback bool) bool {
	if s.Notifications == nil || !s.Notifications.SupportsPushEnabled() {
		return fallback
	}
	return s.Notifications.PushEnabled(key)
}

func (s *Service[R]) BotReplyLanguage() (string, bool) {
	if s.Notifications == nil {
		return "", false
	}
	return s.Notifications.BotReplyLanguage()
}
