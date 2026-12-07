package sqlitedb

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
)

// Owner returns the identity minted for this database handle at Open.
func (d *DB) Owner() Owner {
	if d == nil {
		return Owner{}
	}
	return d.owner
}

// Owner is a handle's name on the effects and receipts it holds.
type Owner struct {
	pid   int
	nonce string
}

func newOwner() Owner {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return Owner{pid: os.Getpid(), nonce: hex.EncodeToString(buf)}
}

func (o Owner) String() string { return strconv.Itoa(o.pid) + ":" + o.nonce }

// Gone reports whether the owner named is provably not running. Anything
// that cannot be proved — a name this code cannot parse, a process table that
// will not answer — is not gone.
func (o Owner) Gone(name string) bool {
	if name == o.String() {
		return false
	}
	pidText, _, ok := strings.Cut(name, ":")
	if !ok {
		return false
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil || pid <= 0 {
		return false
	}
	if pid == o.pid {
		// This pid under another nonce: an earlier handle of this process, or
		// an earlier process the system has since given this pid to. Either
		// way it is not running any more. (A process holding two handles at
		// once would take over its own work; the daemon holds one.)
		return true
	}
	gone, known := ProcessGone(pid)
	return known && gone
}

// ProcessGone asks the system whether a positive PID is provably gone.
func ProcessGone(pid int) (gone, known bool) {
	if pid <= 0 {
		return false, false
	}
	return processGone(pid)
}
