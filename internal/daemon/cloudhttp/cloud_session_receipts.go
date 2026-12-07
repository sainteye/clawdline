package cloudhttp

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// CloudSessionReceipts shares the daemon's durable SQLite handle with the
// Cloud bridge; opening a second store would give admissions a second owner.
func (s *Service) CloudSessionReceipts() receipt.Store {
	if s.runtime.Store == nil {
		return nil
	}
	return s.runtime.Store.Tasks.Receipts
}

// CloudAdmitExecution delegates to the execution feature's fresh terminal
// observation and admission. A build without it fails closed until both land.
func (s *Service) CloudAdmitExecution(ctx context.Context, machine, session, generation string) error {
	if s.runtime.AdmitExecution == nil {
		return errors.New("execution admission is unavailable")
	}
	return s.runtime.AdmitExecution(ctx, machine, session, generation)
}
