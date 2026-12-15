package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// CloseAudited pins the close to the Session whose current conversation and
// execution were checked by the delegating authority.
func (a Actions) CloseAudited(ctx context.Context, audited session.Session) (session.Session, error) {
	return a.close(ctx, audited.ID, false, 0, time.Time{}, &audited)
}

// CancelAudited ends an explicitly cancelled work execution, retaining its
// audited identity even when the ordinary closeability check blocks closure.
func (a Actions) CancelAudited(ctx context.Context, audited session.Session) (session.Session, error) {
	return a.close(ctx, audited.ID, true, 0, time.Time{}, &audited)
}
