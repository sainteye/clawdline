package store

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

// OpenVacuumResult records the outcome of the open-time conditional VACUUM pass.
type OpenVacuumResult = sqlitedb.OpenVacuumResult

// Tests replace this to exercise low-disk and unknown-disk paths through Open.
var openVacuumDiskFree = sqlitedb.DiskFree
