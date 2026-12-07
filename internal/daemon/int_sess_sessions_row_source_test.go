package daemon

import (
	"testing"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// This copy used to answer empty for a row with no backend, so a row only the
// process table listed fell back to the whole reading and read missing while
// iTerm2 could not be asked. It is now the process table's, as everywhere else.
func TestIntSessSessionListRowWithNoBackendIsTheProcessTables(t *testing.T) {
	row := session.Session{ID: "row-1"}
	if got := session.OwningSource(row); got != "ps" {
		t.Fatalf("a backendless row answered by %q, want ps", got)
	}
	inv := session.Inventory{Sources: map[string]bool{"ps": true, "iterm": false}}
	if !daemonports.SessionSourceComplete(inv, row) {
		t.Fatal("a complete process table did not vouch for its own row")
	}
}
