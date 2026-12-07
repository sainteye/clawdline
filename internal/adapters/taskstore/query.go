package taskstore

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
)

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type scanner = ledger.Scanner
