package ports

import (
	"bytes"
	"runtime"
	"strconv"
	"sync"
)

// writers is every goroutine currently inside a write callback, across every
// handle in this process.
var writers sync.Map // goroutine id → struct{}

// goroutineID is the running goroutine's number, read from its own stack
// header ("goroutine 123 [running]:"). It is the only identity a callback
// cannot shed by capturing a different context, which is why the guard uses
// it and not a context value.
func goroutineID() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	field := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	if i := bytes.IndexByte(field, ' '); i > 0 {
		field = field[:i]
	}
	id, _ := strconv.ParseInt(string(field), 10, 64)
	return id
}

// InsideWrite reports whether the calling goroutine is inside a write
// transaction's callback.
func InsideWrite() bool {
	_, ok := writers.Load(goroutineID())
	return ok
}

// EnterWrite marks the calling goroutine as holding the write right until the
// returned function runs.
func EnterWrite() func() {
	id := goroutineID()
	writers.Store(id, struct{}{})
	return func() { writers.Delete(id) }
}
