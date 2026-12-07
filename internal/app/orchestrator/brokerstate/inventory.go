package brokerstate

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

type Inventory = outboxsvc.Inventory

// Digest fields, published so a reader can see what the receipt is over.
var (
	DigestSealed   = []string{"section", "task", "branch", "why", "do", "claims"}
	DigestExcluded = []string{"age_seconds", "created", "state", "head", "dirty", "title", "root_label", "overlaps", "at",
		"declared_writes", "lease_scope", "stored_state", "cause", "target", "merged", "obligation", "settlement"}
)

// OverlapWith is the caller's own claims intersected with a row's, by
// ancestry: a directory claim conflicts with a file inside it.
func OverlapWith(rowClaims, asked []string) []string {
	if len(asked) == 0 {
		return nil
	}
	shared := []string{}
	for _, own := range rowClaims {
		for _, want := range asked {
			if covers(own, want) || covers(want, own) {
				shared = append(shared, own)
				break
			}
		}
	}
	sort.Strings(shared)
	return shared
}

// covers is claim ancestry.
func covers(parent, child string) bool {
	p := strings.TrimSuffix(parent, "/")
	c := strings.TrimSuffix(child, "/")
	return p == c || strings.HasPrefix(c, p+"/")
}

// RootKey is the first eight hex characters of the root's canonical name, the
// short handle a person uses to tell two roots apart on a busy machine.
func RootKey(root *RootRef) string {
	if root == nil || root.SessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(root.Assistant + "\x00" + root.SessionID))
	return hex.EncodeToString(sum[:])[:8]
}
