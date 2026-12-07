package store

import "github.com/sainteye/clawdline/internal/adapters/taskstore"

// WorkV2RootLandingLimit is how many root landings one item keeps. An item re-enters deploying
// once a cycle, so this is many reopenings; at the limit a new landing is
// refused and nothing is evicted.
const WorkV2RootLandingLimit = 64

// RootLandingID returns the durable identity of an item's landing.
func RootLandingID(workID, repository, commit, target string) string {
	return taskstore.RootLandingID(workID, repository, commit, target)
}
