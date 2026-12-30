package cloud

import (
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// drain writes what the spool has. On a reconnect it first re-sends every row
// that was already written and never answered, in ascending sequence order,
// from a list snapshotted **once** — a row settling mid-drain must not be able
// to cause a second write or a skipped one.
func (t *Transport) drain(conn *Conn, done <-chan struct{}, reconnect bool) {
	loop := t.opts.Health.Start(connectionhealth.LoopSpec(connectionhealth.LocDrainLoop))
	defer loop.End(true)
	if reconnect {
		pass := t.drainPass()
		for _, seq := range t.opts.Spool.InFlight() {
			wrote, err := t.resend(conn, seq)
			if errors.Is(err, cloud.ErrKeyEpochHalted) {
				// Nothing is written until recovery; the attempt window
				// settles these rows if it does not come in time.
				t.logf("cloud re-send stopped seq=%d reason=content_key_halted", seq)
				break
			}
			if err != nil {
				t.logf("cloud re-send failed seq=%d reason=%s", seq, FailureCode(err))
				pass.End(false)
				return
			}
			if wrote {
				t.logf("cloud re-sent seq=%d", seq)
			}
		}
		pass.End(true)
	}
	wake := t.opts.Spool.Ready()
	if !t.drainOnce(conn) {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.stopped:
			return
		case <-wake:
		case <-ticker.C:
		}
		_ = loop.Progress(connectionhealth.StageIdle)
		if !t.drainOnce(conn) {
			return
		}
	}
}

// drainPass is the finite phase of one drain pass: the spool's locks, the
// burned-row callbacks and the writes it makes.
func (t *Transport) drainPass() connectionhealth.Handle {
	return t.opts.Health.Start(connectionhealth.DaemonSpec(connectionhealth.StageSpoolQueued,
		connectionhealth.ClassTransport, connectionhealth.LocDrainSend, ""))
}

// drainOnce is one tick of drain, and false once the socket was closed.
func (t *Transport) drainOnce(conn *Conn) bool {
	pass := t.drainPass()
	ok := true
	defer func() { pass.End(ok) }()
	t.opts.Spool.BurnExpired()
	t.settleBurned()
	for {
		var row *SpoolRow
		var werr error
		err := t.fenced(func(keep func(string) bool) error {
			row = t.opts.Spool.SendNextKeyed(keep).Row
			if row != nil {
				werr = conn.WriteTextTraced(PublishFrame(row.Sealed), t.opts.Now().Add(OpeningTimeout), row.Correlation)
			}
			return nil
		})
		if err != nil || row == nil {
			// A halted content key sends nothing this tick, and the next
			// tick asks again: Recover is what reopens it.
			break
		}
		if werr != nil {
			// The row stays `sent`. Whether those bytes reached the relay
			// is unknown, and only the attempt window decides.
			t.logf("cloud publish failed seq=%d reason=%s", row.Seq, FailureCode(werr))
			_ = conn.Close()
			ok = false
			return false
		}
		t.opts.Status.Published()
	}
	t.settleBurned()
	return true
}

// fenced runs one spool write under the content-key fence, with the test a
// row's KeyID must pass to be written. Without a KeyEpoch there is no fence
// and every row passes, which is the legacy behaviour; with one, the
// fence's error (ErrKeyEpochHalted) is returned and fn does not run.
func (t *Transport) fenced(fn func(keep func(string) bool) error) error {
	if t.opts.KeyEpoch == nil {
		return fn(nil)
	}
	return t.opts.KeyEpoch.Use(func(state cloud.ContentKeyState) error {
		return fn(state.Sendable)
	})
}

// resend re-writes one sent row's exact bytes after a reconnect, under the
// fence, and only while the row is still sent and its key still current. A
// row sealed under a retired key is burned, never written. wrote is false for
// a row skipped; err is the write's, or the fence's.
func (t *Transport) resend(conn *Conn, seq uint64) (wrote bool, err error) {
	err = t.fenced(func(keep func(string) bool) error {
		row, found := t.opts.Spool.Row(seq)
		if !found || row.State != SpoolSent {
			return nil
		}
		if keep != nil && !keep(row.KeyID) {
			t.opts.Spool.RetireKeys(keep)
			return nil
		}
		sealed, correlation, err := t.opts.Spool.ResendCorrelated(seq)
		if err != nil {
			return nil
		}
		wrote = true
		return conn.WriteTextTraced(PublishFrame(sealed), t.opts.Now().Add(OpeningTimeout), correlation)
	})
	return wrote, err
}

// settleBurned tells OnSettled about every row the spool burned since the
// last call: past its attempt window with no answer while the socket stayed
// up, gone stale before it could be written, or replaced by a newer screen.
// No receipt will ever settle such a row, so this is the only word its waiter
// gets.
func (t *Transport) settleBurned() {
	if t.opts.Spool == nil {
		return
	}
	burned := t.opts.Spool.TakeBurned()
	if t.opts.OnSettled == nil {
		return
	}
	for _, row := range burned {
		t.opts.OnSettled(row.Recipient, row.Seq, SettleBurned)
	}
}
