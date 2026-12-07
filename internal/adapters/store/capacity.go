package store

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// AntigravityProjectConsentCount includes disabled tombstones: revocations
// never lose their revision or make room for a new Project grant.
func (s *Store) AntigravityProjectConsentCount(ctx context.Context) (int64, error) {
	if err := reading(); err != nil {
		return 0, AntigravityConsentUnreadable
	}
	var n int64
	if err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM antigravity_project_consent`).Scan(&n); err != nil {
		return 0, AntigravityConsentUnreadable
	}
	return n, nil
}

// DBFile is the store's database, under the state directory.
const DBFile = sqlitedb.DBFile

// DBReading measures the database files and disk space for the capacity register.
func DBReading(dir string) capacity.Reading { return sqlitedb.SQLiteCapacity(dir) }

// Reading includes the handle's storage write failures in the capacity reading.
func (s *Store) Reading(dir string) capacity.Reading { return s.base.CapacityMeasure(dir) }
