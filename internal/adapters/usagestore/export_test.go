package usagestore

import (
	"database/sql"
	"time"
)

const (
	SnippetWriteLimitForTest  = snippetWriteLimit
	SnippetWriteWindowForTest = snippetWriteWindow
)

var (
	DecodeTaskResourceForTest   = decodeTaskResource
	SameResourceIdentityForTest = sameResourceIdentity
)

func ClearBotProcessBacklogForTest(db *sql.DB, budget time.Duration, vacuum bool) (BotProcessCleanup, error) {
	return clearBotProcessBacklog(db, budget, vacuum, BotProcessVacuumFreeLimit)
}
