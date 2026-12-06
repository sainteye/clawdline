package antigravityprocess

import (
	"io"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
)

// MinElidedBase64Run is the shortest run of base64 characters inside a JSON
// string that a received frame drops. A native image Read repeats the whole
// picture as base64 in rawOutput and in an image block; nothing here decodes
// or shows those bytes, so they are omitted while the line is read and never
// count against MaxFrameBytes, the transcript, or the wire trace.
const MinElidedBase64Run = acprpc.MinElidedBase64Run

var errFrameTooLong = acprpc.ErrFrameTooLong

// frameReader delegates newline-delimited JSON-RPC frame reading and base64
// elision to the shared acprpc.FrameReader.
type frameReader struct {
	inner *acprpc.FrameReader
}

func newFrameReader(r io.Reader, max int) *frameReader {
	return &frameReader{inner: acprpc.NewFrameReader(r, max)}
}

func (f *frameReader) next() ([]byte, error) {
	return f.inner.Next()
}
