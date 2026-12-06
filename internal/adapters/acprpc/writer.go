package acprpc

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrWriteNotStarted marks an error that occurred before any byte was written
// to the underlying pipe, allowing callers to treat the request as safely
// unexecuted without failing sibling in-flight requests.
var ErrWriteNotStarted = errors.New("ACP write not started")

// BeforeWriteError wraps an error proven to occur before any byte of the frame
// reached the transport pipe. It satisfies both errors.Is(..., ErrWriteNotStarted)
// and the BeforeWrite() bool interface while unwrapping to its underlying cause.
type BeforeWriteError struct {
	Err error
}

func (e BeforeWriteError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return ErrWriteNotStarted.Error()
}

func (e BeforeWriteError) Unwrap() error { return e.Err }

// BeforeWrite reports that no byte was written to the subprocess pipe.
func (e BeforeWriteError) BeforeWrite() bool { return true }

// Is matches ErrWriteNotStarted so callers can use errors.Is(err, ErrWriteNotStarted).
func (e BeforeWriteError) Is(target error) bool { return target == ErrWriteNotStarted }

// WrapBeforeWrite wraps err in BeforeWriteError so callers always receive a
// distinct before-write envelope implementing both BeforeWrite() bool and
// errors.Is(..., ErrWriteNotStarted), even when err itself already carries a
// domain error type or one of those markers. It returns nil if err is nil.
func WrapBeforeWrite(err error) error {
	if err == nil {
		return nil
	}
	if bw, ok := err.(BeforeWriteError); ok {
		return bw
	}
	return BeforeWriteError{Err: err}
}

// IsBeforeWrite reports whether err proves no byte was written to the pipe.
func IsBeforeWrite(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrWriteNotStarted) {
		return true
	}
	var bw interface{ BeforeWrite() bool }
	return errors.As(err, &bw) && bw.BeforeWrite()
}

type strippedBeforeWriteError struct {
	msg   string
	cause error
}

func (e strippedBeforeWriteError) Error() string { return e.msg }
func (e strippedBeforeWriteError) Unwrap() error { return e.cause }

// StripBeforeWrite removes any before-write marker (BeforeWriteError,
// ErrWriteNotStarted, or BeforeWrite() bool) from err while preserving all
// other errors in the chain for errors.Is / errors.As. Use this before
// broadcasting a terminal transport failure to already-written requests.
func StripBeforeWrite(err error) error {
	if err == nil || !IsBeforeWrite(err) {
		return err
	}
	if err == ErrWriteNotStarted {
		return errors.New(ErrWriteNotStarted.Error())
	}
	if bw, ok := err.(BeforeWriteError); ok {
		if bw.Err == nil {
			return errors.New(ErrWriteNotStarted.Error())
		}
		return StripBeforeWrite(bw.Err)
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		parts := multi.Unwrap()
		cleaned := make([]error, 0, len(parts))
		for _, part := range parts {
			if c := StripBeforeWrite(part); c != nil {
				cleaned = append(cleaned, c)
			}
		}
		if len(cleaned) == 0 {
			return errors.New(err.Error())
		}
		return errors.Join(cleaned...)
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		inner := wrapped.Unwrap()
		if bw, isBW := err.(interface{ BeforeWrite() bool }); isBW && bw.BeforeWrite() {
			if inner == nil {
				return errors.New(err.Error())
			}
			return StripBeforeWrite(inner)
		}
		return strippedBeforeWriteError{msg: err.Error(), cause: StripBeforeWrite(inner)}
	}
	return errors.New(err.Error())
}

// WriteLine writes frame followed by a single newline to w without mutating
// frame's backing array. It returns io.ErrShortWrite if fewer bytes than
// len(frame)+1 were written with a nil error.
func WriteLine(w io.Writer, frame []byte) (int, error) {
	line := make([]byte, len(frame)+1)
	copy(line, frame)
	line[len(frame)] = '\n'
	n, err := w.Write(line)
	if err == nil && n != len(line) {
		return n, io.ErrShortWrite
	}
	return n, err
}

// DeadlineWriter is a pipe/file writer supporting write deadlines (such as *os.File).
type DeadlineWriter interface {
	io.Writer
	SetWriteDeadline(time.Time) error
}

// ErrWriteDeadlineFailed reports that SetWriteDeadline itself failed before
// writing began.
var ErrWriteDeadlineFailed = errors.New("ACP write deadline failed")

// ErrPartialWrite reports that a write failed or wrote fewer bytes than the
// full payload after writing may already have started; a possibly transmitted
// prefix must never be retried on this pipe.
var ErrPartialWrite = errors.New("ACP partial or failed write")

// transportWriteError carries one mutually-exclusive transport failure sentinel
// without exposing any underlying error's before-write markers.
type transportWriteError struct {
	sentinel error
	detail   string
}

func (e transportWriteError) Error() string {
	if e.detail == "" {
		return e.sentinel.Error()
	}
	return e.sentinel.Error() + ": " + e.detail
}

func (e transportWriteError) Is(target error) bool { return target == e.sentinel }

func wrapTransportWriteError(sentinel, cause error) error {
	detail := ""
	if cause != nil {
		detail = cause.Error()
	}
	return transportWriteError{sentinel: sentinel, detail: detail}
}

// WriteDeadlineBytes writes b to w using ctx's deadline and cancellation.
// The caller must serialize concurrent writes to w before calling this helper.
//
// Semantics:
//   - If ctx is already done before writing, returns BeforeWriteError(ctx.Err()).
//   - If SetWriteDeadline fails, returns ErrWriteDeadlineFailed (never before-write).
//   - Installs context.AfterFunc to interrupt a blocked Write on ctx cancellation
//     and drains the callback before returning so it cannot poison the next writer's deadline.
//   - Runs before() after setting up interruption; any error returns BeforeWriteError(err).
//   - If w.Write returns n == 0 while ctx.Err() != nil, returns BeforeWriteError(ctx.Err()).
//   - If w.Write returns an error or n != len(b), returns ErrPartialWrite (never before-write).
func WriteDeadlineBytes(ctx context.Context, w DeadlineWriter, b []byte, before func() error) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, WrapBeforeWrite(err)
	}
	deadline, _ := ctx.Deadline()
	if err := w.SetWriteDeadline(deadline); err != nil {
		return 0, wrapTransportWriteError(ErrWriteDeadlineFailed, err)
	}
	// Interrupt a blocked pipe on cancellation even for an otherwise open-ended turn.
	// Drain the callback before releasing the caller's lock, so it cannot affect
	// the next writer's deadline.
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = w.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
	}()
	if before != nil {
		if err := before(); err != nil {
			return 0, WrapBeforeWrite(err)
		}
	}
	n, err := w.Write(b)
	if n == 0 && ctx.Err() != nil {
		return 0, WrapBeforeWrite(ctx.Err())
	}
	if err != nil || n != len(b) {
		if err == nil {
			err = io.ErrShortWrite
		}
		return n, wrapTransportWriteError(ErrPartialWrite, err)
	}
	return n, nil
}
