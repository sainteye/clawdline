// Package acprpc provides shared JSON-RPC 2.0 framing, strict message parsing,
// before-write error semantics, line writing, and pending-request correlation
// for ACP subprocess adapters without coupling their domain state machines.
package acprpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// MinElidedBase64Run is the shortest run of base64 characters inside a JSON
// string that a received frame drops. A native image Read repeats the whole
// picture as base64 in rawOutput and in an image block; nothing here decodes
// or shows those bytes, so they are omitted while the line is read and never
// count against MaxFrameBytes, the transcript, or the wire trace.
const MinElidedBase64Run = 8 << 10

var (
	// ErrFrameTooLong reports an incoming line that exceeds the configured frame bound.
	ErrFrameTooLong = errors.New("frame too long")
	// ErrInvalidFrame reports malformed JSON or a missing/invalid jsonrpc 2.0 marker.
	ErrInvalidFrame = errors.New("invalid JSON-RPC 2.0 frame")
	// ErrInvalidResponse reports a syntactically valid frame that violates JSON-RPC 2.0 response rules.
	ErrInvalidResponse = errors.New("invalid JSON-RPC 2.0 response")
	// ErrUnexpectedID reports a response whose id does not match the expected request id.
	ErrUnexpectedID = errors.New("unexpected JSON-RPC 2.0 response id")
)

// Frame is a JSON-RPC 2.0 request, notification, or response envelope.
type Frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is the structured error object carried by a JSON-RPC 2.0 error response.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// MarshalFrame ensures jsonrpc is "2.0" and marshals f without a trailing newline.
func MarshalFrame(f Frame) ([]byte, error) {
	f.JSONRPC = "2.0"
	return json.Marshal(f)
}

// MarshalLine ensures jsonrpc is "2.0" and marshals f with a trailing newline.
func MarshalLine(f Frame) ([]byte, error) {
	b, err := MarshalFrame(f)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// MarshalRaw marshals v to json.RawMessage for Frame params or results.
func MarshalRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// FrameReader reads newline-delimited JSON-RPC frames with a strict upper bound.
// It keeps at most MinElidedBase64Run bytes of any base64 run it may still drop,
// so memory stays within max plus one run however large the provider's line is.
type FrameReader struct {
	r   *bufio.Reader
	max int
	out []byte
}

// NewFrameReader constructs a bounded FrameReader with base64 elision.
func NewFrameReader(r io.Reader, max int) *FrameReader {
	return &FrameReader{r: bufio.NewReaderSize(r, 64<<10), max: max}
}

func base64Byte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '='
}

// Next returns one frame without its newline. The returned slice aliases
// FrameReader's internal buffer and is overwritten on the next call to Next;
// callers that retain the bytes across calls must copy them. A base64 run is
// only ever replaced inside a JSON string and never contains a quote or
// backslash other than an escaped slash, so the frame stays the same JSON with
// a shorter string.
func (f *FrameReader) Next() ([]byte, error) {
	f.out = f.out[:0]
	inString := false
	runStart, runBytes := -1, 0
	endRun := func() {
		if runStart >= 0 && runBytes >= MinElidedBase64Run {
			f.out = append(f.out[:runStart], "[clawdline omitted "+strconv.Itoa(runBytes)+" base64 characters]"...)
		}
		runStart, runBytes = -1, 0
	}
	addRun := func(b ...byte) {
		if runStart < 0 {
			runStart = len(f.out)
		}
		if runBytes < MinElidedBase64Run {
			f.out = append(f.out, b...)
		}
		runBytes += len(b)
	}
	for {
		c, err := f.r.ReadByte()
		if err != nil {
			endRun()
			if err == io.EOF && len(f.out) > 0 {
				return f.out, f.check()
			}
			return nil, err
		}
		if c == '\n' {
			endRun()
			return f.out, f.check()
		}
		switch {
		case !inString:
			inString = c == '"'
			f.out = append(f.out, c)
		case c == '"':
			endRun()
			inString = false
			f.out = append(f.out, c)
		case c == '\\':
			if next, err := f.r.Peek(1); err == nil && next[0] == '/' {
				_, _ = f.r.ReadByte()
				addRun('\\', '/')
				continue
			}
			endRun()
			f.out = append(f.out, c)
			if next, err := f.r.ReadByte(); err == nil && next != '\n' {
				f.out = append(f.out, next)
			} else if err == nil {
				return f.out, f.check()
			}
		case base64Byte(c):
			addRun(c)
		default:
			endRun()
			f.out = append(f.out, c)
		}
		if len(f.out)-MinElidedBase64Run > f.max {
			return nil, ErrFrameTooLong
		}
	}
}

func (f *FrameReader) check() error {
	if len(f.out) > f.max {
		return ErrFrameTooLong
	}
	return nil
}

// LineReader reads complete newline-delimited JSON-RPC 2.0 frames without an
// incoming frame count or line length ceiling (e.g., when session/load replays
// history before its response). Callers only use this for trusted local
// subprocess pipes whose lifecycle is bounded by turn/process deadlines.
type LineReader struct {
	r *bufio.Reader
}

// NewLineReader constructs a LineReader over r.
func NewLineReader(r io.Reader) *LineReader {
	return &LineReader{r: bufio.NewReader(r)}
}

// ReadFrame reads the next newline-delimited JSON-RPC 2.0 frame.
// It returns io.EOF on clean end of stream, the underlying read error when
// reading fails before any bytes are read, or ErrInvalidFrame when JSON
// decoding fails or jsonrpc is not "2.0".
func (l *LineReader) ReadFrame() (Frame, error) {
	line, readErr := l.r.ReadBytes('\n')
	if len(line) == 0 && readErr != nil {
		return Frame{}, readErr
	}
	var f Frame
	if err := json.Unmarshal(line, &f); err != nil || f.JSONRPC != "2.0" {
		return Frame{}, ErrInvalidFrame
	}
	return f, nil
}

// ParseStrictObject decodes a top-level JSON object while rejecting duplicate
// direct keys (including escaped aliases) and trailing tokens.
func ParseStrictObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, ErrInvalidFrame
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, ErrInvalidFrame
		}
		key, ok := t.(string)
		if !ok {
			return nil, ErrInvalidFrame
		}
		if _, exists := m[key]; exists {
			return nil, ErrInvalidFrame
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, ErrInvalidFrame
		}
		m[key] = v
	}
	if _, err := d.Token(); err != nil {
		return nil, ErrInvalidFrame
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrInvalidFrame
	}
	return m, nil
}

// EqualString reports whether raw decodes as a JSON string equal to want.
func EqualString(raw []byte, want string) bool {
	var got string
	return json.Unmarshal(raw, &got) == nil && got == want
}

// ValidID reports whether raw is a valid JSON-RPC 2.0 request ID (string or int64).
func ValidID(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		var id string
		return json.Unmarshal(raw, &id) == nil
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return false
	}
	_, err := n.Int64()
	return err == nil
}

// ParseStrictResponse validates a strict JSON-RPC 2.0 response frame against
// expectedID. It returns:
//   - (result, nil, nil) when result is a valid strict JSON object;
//   - (nil, &RPCError{Code: code, Message: msg}, nil) when the response carries a valid RPC error;
//   - (nil, nil, ErrUnexpectedID) when the frame fails object parsing or id mismatches;
//   - (nil, nil, ErrInvalidResponse) when params exist, result/error are both absent or both present,
//     the error object is malformed, or the result is not a strict JSON object.
func ParseStrictResponse(frame []byte, expectedID string) (json.RawMessage, *RPCError, error) {
	m, err := ParseStrictObject(frame)
	if err != nil || string(bytes.TrimSpace(m["id"])) != expectedID {
		return nil, nil, ErrUnexpectedID
	}
	if !EqualString(m["jsonrpc"], "2.0") {
		return nil, nil, ErrInvalidResponse
	}
	if _, exists := m["method"]; exists {
		return nil, nil, ErrInvalidResponse
	}
	if _, exists := m["params"]; exists {
		return nil, nil, ErrInvalidResponse
	}
	r, hasResult := m["result"]
	e, hasError := m["error"]
	if hasResult == hasError {
		return nil, nil, ErrInvalidResponse
	}
	if hasError {
		em, err := ParseStrictObject(e)
		var code int64
		var message string
		if err != nil || len(em["code"]) == 0 || bytes.Equal(em["code"], []byte("null")) ||
			len(em["message"]) == 0 || em["message"][0] != '"' ||
			json.Unmarshal(em["code"], &code) != nil || json.Unmarshal(em["message"], &message) != nil {
			return nil, nil, ErrInvalidResponse
		}
		return nil, &RPCError{Code: int(code), Message: message, Data: em["data"]}, nil
	}
	if _, err := ParseStrictObject(r); err != nil {
		return nil, nil, ErrInvalidResponse
	}
	return r, nil, nil
}
