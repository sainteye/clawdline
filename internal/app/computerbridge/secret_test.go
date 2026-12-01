package computerbridge

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

type flipVerifier struct {
	field   string
	focused atomic.Bool
}

func (v *flipVerifier) VerifySecretTarget(_ context.Context, c computer.SecretTargetCheck) error {
	if c.ElementToken != v.field || !v.focused.Load() {
		return computer.Refuse(computer.CodeTargetUnverified, "no")
	}
	return nil
}

func secretEnv(t *testing.T, v computer.SecretFieldVerifier) *env {
	e := newEnv(t, func(o *Options) { o.Secret = v })
	e.enable(t, computer.AppPolicyAllowlist, "com.ok")
	for _, c := range []struct{ tool, args string }{{"list_windows", `{}`}, {"get_window_state", `{"window_id":"w1"}`}} {
		if _, err := call(e, alice, c.tool, c.args); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func TestSecretInputFailsClosed(t *testing.T) {
	const secret = "s3cr3t-value"
	ctx := context.Background()
	// The default verifier never admits a secret.
	e := secretEnv(t, nil)
	n := e.d.n.Load()
	wantCode(t, e.b.PreflightSecretInput(ctx, alice, SecretInput{ElementToken: "s1:2"}), computer.CodeTargetUnverified)
	wantCode(t, e.b.ExecuteSecretInput(ctx, alice, SecretInput{ElementToken: "s1:2"}, []byte(secret)), computer.CodeTargetUnverified)
	if e.d.n.Load() != n {
		t.Fatal("dispatched under the fail-closed verifier")
	}

	v := &flipVerifier{field: "s1:2"}
	v.focused.Store(true)
	e = secretEnv(t, v)
	n = e.d.n.Load()
	wantCode(t, e.b.ExecuteSecretInput(ctx, alice, SecretInput{ElementToken: "s1:9"}, []byte(secret)), computer.CodeTargetUnverified)
	if err := e.b.PreflightSecretInput(ctx, alice, SecretInput{ElementToken: "s1:2"}); err != nil {
		t.Fatal(err)
	}
	v.focused.Store(false) // focus moved between preflight and execution
	wantCode(t, e.b.ExecuteSecretInput(ctx, alice, SecretInput{ElementToken: "s1:2"}, []byte(secret)), computer.CodeTargetUnverified)
	if e.d.n.Load() != n {
		t.Fatal("dispatched to an unverified field")
	}
	v.focused.Store(true)
	if err := e.b.ExecuteSecretInput(ctx, alice, SecretInput{ElementToken: "s1:2"}, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	if e.d.n.Load() != n+1 {
		t.Fatal("verified secret not dispatched")
	}
	if strings.Contains(readFile(t, filepath.Join(e.dir, auditFile)), secret) {
		t.Fatal("secret in audit")
	}
	for _, r := range e.b.Audit(nil, 0) {
		if strings.Contains(r.App+r.Op+string(r.RefusalCode), secret) {
			t.Fatal("secret in audit row")
		}
	}
}
