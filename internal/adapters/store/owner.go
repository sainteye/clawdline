package store

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

// ProcessGone asks the system whether a process exists: gone is positive
// ("no such process"), and known false is a system that would not say —
// which is never a reason to treat the process as gone.
func ProcessGone(pid int) (gone, known bool) {
	return sqlitedb.ProcessGone(pid)
}
