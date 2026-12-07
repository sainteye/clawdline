package repository

import (
	"errors"
)

// WorktreeEntry is one checkout as `git worktree list --porcelain` names it.
type WorktreeEntry struct {
	Path     string
	Head     string
	Branch   string // refs/heads/…, empty when detached
	Detached bool
	Locked   bool
	Prunable bool
}

// Snapshot is what a checkout holds, as git objects: the commit it is on, that
// commit's tree, and the tree of everything in the checkout that is not
// ignored — tracked edits, deletions and untracked files alike.
//
// Tree == HeadTree is the only "clean" this package gives: `status --porcelain`
// is a report for a person, and a tree id is the thing a later reader can
// compare with and a patch can be checked against.
type Snapshot struct {
	Head     string
	HeadTree string
	Tree     string
}

// Dirty is whether the checkout holds anything its commit does not.
func (s Snapshot) Dirty() bool { return s.Tree != s.HeadTree }

// ErrRefExists is a CreateRef that found the ref already there.
var ErrRefExists = errors.New("ref already exists")

// Presence is, for every path a delivery base..head changed, where a tree
// stands on that path: Kept still holds the delivery's change, Reverted holds
// the path as it was before the delivery, and Unknown is neither — the lines
// have moved on, or a generated file was regenerated from other sources.
type Presence struct {
	Kept     int
	Reverted int
	Unknown  int
}

// Gone reports whether a tree shows the delivery backed out: at least one of
// its paths is back where it started and none still carries its change. A
// tree in which any part of the delivery is still recognisable is not gone,
// so a partial revert reads as present.
func (p Presence) Gone() bool { return p.Kept == 0 && p.Reverted > 0 }
