//go:build darwin || linux

package antigravityprocess

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
)

func TestTypedBeforeWriteRefusalKeepsProcessAlive(t *testing.T) {
	c, dir := fake(t, "happy", nil)
	ready(t, c)
	denied := &Error{Code: "synthetic_gate_denied", Delivery: NotWritten}
	writes := 0
	_, err := c.PromptChecked(context.Background(), "refused", func() error { return denied }, func() { writes++ })
	if !errors.Is(err, denied) || !acprpc.IsBeforeWrite(err) || writes != 0 || len(methods(t, dir)) != 3 {
		t.Fatalf("refusal sent or did not preserve before-write cause: %v, writes=%d", err, writes)
	}
	if _, err := c.Prompt(context.Background(), "permitted"); err != nil {
		t.Fatalf("typed before-write refusal unexpectedly shut down healthy process: %v", err)
	}
}
