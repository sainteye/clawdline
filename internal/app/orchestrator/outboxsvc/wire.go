package outboxsvc

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// Visibility is which section a row is in.
type Visibility string

const (
	VisibilityLive     Visibility = "live"
	VisibilityUnlanded Visibility = "unlanded"
	VisibilitySettled  Visibility = "settled"
	VisibilityUnmerged Visibility = "unmerged"
	// VisibilityUnreadable is a stored row nobody can decode (D05 ②). It is a
	// section of its own because it belongs to none of the others: whether it
	// is running, delivered or settled is exactly what cannot be read.
	VisibilityUnreadable Visibility = "unreadable"
)

// InventoryRow is one row of one section, in the wire's own vocabulary.
//
// It is one struct for three sections because the digest treats them as one,
// and because a reader comparing sections should not have to compare struct
// shapes as well. The JSON each section publishes is assembled in the transport
// from these fields; a key absent from a section is absent there, not empty.
type InventoryRow struct {
	Section   Visibility
	Task      string
	Title     string
	State     model.State
	Assistant string
	Claims    []string
	Age       int
	Do        string
	RootLabel string
	RootKey   string
	Branch    string
	Head      string
	Landing   model.LandingState
	Why       string
	Path      string
	OnDisk    bool
	Branched  bool
	Overlaps  []string
	// DeclaredWrites is what the task said at dispatch it would write — the
	// landing write set — whatever its lease became (D21). Nil when it cannot
	// be known: an unreadable row, or one written before W1 by a broker that
	// erased an isolated task's list.
	DeclaredWrites []string
	LeaseScope     string
	// Target is the branch the landing record names, empty while the root
	// has not named one (D19). Merged is whether the delivery branch is on
	// that target — nil when it cannot be said, which includes every row
	// with no target: the repository's HEAD is not a stand-in for a
	// decision nobody made.
	Target string
	Merged *bool
	// Obligation is what a pending landing means now (#35), derived from the
	// beat's last reading and never stored.
	Obligation model.Obligation
	// StoredState and Cause are an unreadable row's lifted state column and
	// the decoder's own sentence; Project and Created are the columns stored
	// beside its record, which stay readable when the record does not.
	StoredState string
	Cause       string
	Project     string
	Created     time.Time
}

// Inventory is the whole answer.
type Inventory struct {
	Schema     int
	Repository string
	Generation string
	Live       []InventoryRow
	Unlanded   []InventoryRow
	Droppable  []InventoryRow
	Unreadable []InventoryRow
	At         time.Time
	// TaskRoot is where this daemon's task directories live. **It is this
	// daemon's own addition**: the Swift broker hardcodes /tmp/.clawdline, and
	// a caller that must write task.json before dispatching has to be able to
	// find out where. It is outside the digest, because it is a fact about the
	// daemon and not about the repository's work.
	TaskRoot string
}

// The inventory's own JSON, assembled once.
//
// This is the one payload on this daemon built as a map rather than as a
// generated type, and the reason is specific rather than convenient: the 409
// `stale_inventory` refusal carries **the whole 200 body** inside its error
// object, so that recovering from a stale receipt is one round trip. Those two
// have to be the same bytes. Two assemblers — one for the route, one for the
// refusal — is exactly the drift this repository's generator exists to prevent,
// and the generator cannot help here because the refusal's envelope is a
// heterogeneous `error` object rather than a named type.
//
// The three sections publish three different key sets on purpose, copied from
// the Swift app: `live` carries `assistant` and `overlaps` and no `head`;
// `unlanded` carries `head`, `landing` and `why` and no `assistant`; and
// `droppable` carries neither `claims` nor `state`. A reader that finds a key
// it did not expect is reading the wrong section, which is a better failure
// than one uniform shape where every absence means the same nothing.

// InventoryPayload is the body of GET /v1/orchestrator/inventory.
func InventoryPayload(inv Inventory, sealed, excluded []string, unreadableState model.State) map[string]any {
	live := make([]map[string]any, 0, len(inv.Live))
	for _, row := range inv.Live {
		item := map[string]any{
			"task":        row.Task,
			"title":       row.Title,
			"state":       string(row.State),
			"assistant":   row.Assistant,
			"claims":      row.Claims,
			"age_seconds": row.Age,
			"do":          row.Do,
			"root_label":  Nullable(row.RootLabel),
			"root_key":    Nullable(row.RootKey),
			"branch":      Nullable(row.Branch),
			"lease_scope": row.LeaseScope,
		}
		addDeclared(item, row)
		// `overlaps` appears only when the caller asked with `claims=`. An
		// empty array would say "nothing of yours is in the way", which is a
		// different answer from "you did not ask".
		if row.Overlaps != nil {
			item["overlaps"] = row.Overlaps
		}
		live = append(live, item)
	}
	unlanded := make([]map[string]any, 0, len(inv.Unlanded))
	for _, row := range inv.Unlanded {
		item := map[string]any{
			"task":        row.Task,
			"title":       row.Title,
			"state":       string(row.State),
			"claims":      row.Claims,
			"age_seconds": row.Age,
			"do":          row.Do,
			"branch":      Nullable(row.Branch),
			"head":        Nullable(row.Head),
			"landing":     Nullable(string(row.Landing)),
			"why":         Nullable(row.Why),
			"lease_scope": row.LeaseScope,
			// The landing's own target, null until the root names one; and
			// whether the branch is on it, null when that cannot be said —
			// including whenever there is no target to ask about (D19).
			"target":     Nullable(row.Target),
			"merged":     nil,
			"obligation": Nullable(string(row.Obligation)),
		}
		if row.Merged != nil {
			item["merged"] = *row.Merged
		}
		addDeclared(item, row)
		unlanded = append(unlanded, item)
	}
	// A row this daemon stored and cannot decode (D05 ②). No `claims`, no
	// `title`, no `branch`: those are inside the part that cannot be read,
	// and an empty value in their place would be a claim about them.
	unreadable := make([]map[string]any, 0, len(inv.Unreadable))
	for _, row := range inv.Unreadable {
		unreadable = append(unreadable, map[string]any{
			"task":         row.Task,
			"state":        string(unreadableState),
			"stored_state": Nullable(row.StoredState),
			"assistant":    Nullable(row.Assistant),
			"age_seconds":  row.Age,
			"do":           row.Do,
			"why":          row.Why,
			"cause":        row.Cause,
		})
	}
	droppable := make([]map[string]any, 0, len(inv.Droppable))
	for _, row := range inv.Droppable {
		var path any
		if row.OnDisk {
			path = row.Path
		}
		droppable = append(droppable, map[string]any{
			"task":          row.Task,
			"title":         row.Title,
			"branch":        Nullable(row.Branch),
			"path":          path,
			"branch_exists": row.Branched,
			// The landing state that made the delivery finished: landed,
			// incorporated, nothing_to_land or abandoned; null for a legacy
			// row with no landing record.
			"settlement":  Nullable(string(row.Landing)),
			"why":         row.Why,
			"age_seconds": row.Age,
			"do":          row.Do,
		})
	}
	return map[string]any{
		"schema_version": inv.Schema,
		"repository":     inv.Repository,
		"generation":     inv.Generation,
		"live":           live,
		"unlanded":       unlanded,
		"droppable":      droppable,
		"unreadable":     unreadable,
		"digest": map[string]any{
			"sealed":   sealed,
			"excluded": excluded,
		},
		"task_root": inv.TaskRoot,
		"at":        inv.At.Unix(),
	}
}

// addDeclared puts a row's declared write set on it: the list when it is
// known, null when it is not — an isolated task stored before W1 had its list
// erased, and `[]` in its place would say it wrote nothing.
func addDeclared(item map[string]any, row InventoryRow) {
	if row.DeclaredWrites == nil {
		item["declared_writes"] = nil
		return
	}
	item["declared_writes"] = row.DeclaredWrites
}

// Nullable is how an unset string reaches the wire: present, and null.
//
// Absent and null are different promises. A client written against "the key is
// always there and may be null" breaks on a key that vanishes, and the Swift
// console is written against the first.
func Nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}
