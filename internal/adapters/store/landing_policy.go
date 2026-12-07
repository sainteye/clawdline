package store

import (
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

import "github.com/sainteye/clawdline/internal/adapters/taskstore"

const WorkV2RootLandingLimit = ledger.WorkV2RootLandingLimit

// RootLandingID returns the durable identity of an item's landing.
func RootLandingID(workID, repository, commit, target string) string {
	return taskstore.RootLandingID(workID, repository, commit, target)
}
