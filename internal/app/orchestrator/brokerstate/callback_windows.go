//go:build windows

package brokerstate

import (
	"errors"
	"os"
	"time"
)

// CallbackSupported: not yet. internal/adapters/supervisor cannot stop a
// process tree on Windows (it needs a Job Object), and a command this daemon
// could not stop is one it does not start.
const CallbackSupported = false

var errNoCallbacks = errors.New("callbacks are not supported on Windows")

type CallbackProcess struct {
	Pid  int
	Pgid int
}

func StartCallbackProcess(Record, CallbackFiles, func() error) (*CallbackProcess, error) {
	return nil, errNoCallbacks
}
func (p *CallbackProcess) Wait() (*int, string) { return nil, "" }
func LockHeld(string) (bool, error)             { return false, errNoCallbacks }
func Fence(string) (*os.File, error)            { return nil, errNoCallbacks }
func Unfence(*os.File)                          {}
func SameGroup(int, int) bool                   { return false }
func CallbackGroupPresence(int) string          { return "unknown" }
func StopGroup(int, time.Duration) error        { return errNoCallbacks }
