package taskresource

import (
	"errors"
)

var ErrInventoryIncomplete = errors.New("resource_inventory_limit")

type Snapshot struct {
	Measured        bool   `json:"measured"`
	Logical         int64  `json:"logical_bytes"`
	Allocated       int64  `json:"allocated_bytes"`
	AllocationKnown bool   `json:"allocation_known"`
	Files           int    `json:"files"`
	Digest          string `json:"digest"`
}

// ErrScratchChanged means the opened tree no longer matches the reviewed scratch.
var ErrScratchChanged = errors.New("legacy_scratch_changed")
