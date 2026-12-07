package botsvc

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type EffectAppender interface {
	AppendEffectTx(context.Context, *sql.Tx, ledger.Effect) error
}

type EffectReader interface {
	Effects(ctx context.Context, kind, subject string) ([]ledger.Effect, error)
}

// PushDelivery uses the outbox's notification transport with the effective Bot
// language chosen by the broker.
type PushDelivery struct {
	Port     outboxsvc.NotificationPort
	Language func() string
}

func (p PushDelivery) canPush() bool {
	return p.Port != nil && p.Port.SupportsPush()
}

func (p PushDelivery) enabled(key string) bool {
	return p.Port == nil || !p.Port.SupportsPushEnabled() || p.Port.PushEnabled(key)
}

// PermissionReader prefers the configured notification reader, then the
// assistant host's late attachment.
func (s *Service[R]) PermissionReader(p outboxsvc.NotificationPort) func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
	if p != nil && p.SupportsBotPermission() {
		return p.BotPermission
	}
	return s.permissionReader()
}
