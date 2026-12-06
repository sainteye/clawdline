package botconnectorvault

import (
	"context"
	"database/sql"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AttachInventory binds connector credential management, revision-checked
// execution capture, suspension, and secret-target usage reporting to a
// botcapabilities.Inventory. Source composition, never a request, owns the
// registry identity; a fresh disabled source creates no schema or directory.
func AttachInventory(i botcapabilities.Inventory, db *sql.DB, account, machine string) botcapabilities.Inventory {
	var mu sync.Mutex
	var registry *Registry
	get := func(ctx context.Context) (*Registry, error) {
		mu.Lock()
		defer mu.Unlock()
		if registry != nil {
			return registry, nil
		}
		r, err := New(ctx, db, i.State, account, machine)
		if err == nil {
			registry = r
		}
		return r, err
	}
	i.Credential = func(ctx context.Context, b pa.Bot, ref pa.ExtensionRef) ([]byte, error) {
		r, err := get(ctx)
		if err != nil {
			return nil, err
		}
		value, _, err := r.Get(ctx, Scope{Bot: b, Ref: ref})
		return value, err
	}
	i.CaptureCredentialWithCleanup = func(b pa.Bot, ref pa.ExtensionRef) (func(context.Context) ([]byte, error), func(context.Context) error, func(context.Context) error) {
		var lock sync.Mutex
		var revision int64
		var release, quarantine func(context.Context) error
		var released bool
		credential := func(ctx context.Context) ([]byte, error) {
			lock.Lock()
			defer lock.Unlock()
			if released {
				return nil, &pa.Failure{Code: pa.Revoked, Field: "connector_credential"}
			}
			r, err := get(ctx)
			if err != nil {
				return nil, err
			}
			scope := Scope{Bot: b, Ref: ref}
			if revision == 0 {
				value, now, done, unknown, err := r.Acquire(ctx, scope)
				if err != nil {
					return nil, err
				}
				revision, release, quarantine = now, done, unknown
				return value, nil
			}
			if err = r.Check(ctx, scope, revision); err != nil {
				return nil, err
			}
			value, now, err := r.Get(ctx, scope)
			if err != nil {
				return nil, err
			}
			if now != revision {
				for idx := range value {
					value[idx] = 0
				}
				return nil, &pa.Failure{Code: pa.Revoked, Field: "connector_credential"}
			}
			return value, nil
		}
		done := func(ctx context.Context) error {
			lock.Lock()
			defer lock.Unlock()
			if released {
				return nil
			}
			if release != nil {
				if err := release(ctx); err != nil {
					return err
				}
			}
			released = true
			return nil
		}
		unknown := func(ctx context.Context) error {
			lock.Lock()
			defer lock.Unlock()
			if quarantine != nil {
				return quarantine(ctx)
			}
			return nil
		}
		return credential, done, unknown
	}
	i.CredentialAction = func(ctx context.Context, b pa.Bot, q pa.ConnectorCredentialAction, value []byte, secret bool, admit func(context.Context) error) (pa.ConnectorCredential, error) {
		r, err := get(ctx)
		if err != nil {
			return pa.ConnectorCredential{}, err
		}
		scope := Scope{Bot: b, Ref: q.Ref, Authority: q.Authority}
		if q.Action == "status" {
			if err = admit(ctx); err != nil {
				return pa.ConnectorCredential{}, err
			}
			return r.Status(ctx, scope)
		}
		return r.Apply(ctx, scope, q, value, secret, admit)
	}
	i.SuspendCredentials = func(ctx context.Context) error {
		mu.Lock()
		r := registry
		mu.Unlock()
		if r != nil {
			return r.Suspend(ctx)
		}
		return nil
	}
	i.CredentialTargetUsage = func() (int, bool) {
		mu.Lock()
		r := registry
		mu.Unlock()
		if r == nil {
			return 0, true
		}
		return r.SecretTargetUsage(), true
	}
	return i
}
