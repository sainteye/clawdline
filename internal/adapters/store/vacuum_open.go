package store

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

// Tests replace this to exercise low-disk and unknown-disk paths through Open.
var openVacuumDiskFree = sqlitedb.DiskFree
