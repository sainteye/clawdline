package ledger

import (
	"errors"
)

// ErrConflict is a compare-and-set that found the row no longer at the
// version its writer read. Nothing was written; the writer's decision was
// about a row that has since changed.
var ErrConflict = errors.New("store conflict: the row changed since it was read")
