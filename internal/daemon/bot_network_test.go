package daemon

import (
	"context"
	"testing"

	adapter "github.com/sainteye/clawdline/internal/adapters/botnetwork"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type fakeBotNetworkStore struct {
	httptransport.BotNetworkStore
}

func TestBotNetworkAdapterReturnsUntypedNilOnErrorsAndChecksAuthorityStore(t *testing.T) {
	port := newBotNetworkAdapter()

	// NewStore failure must return an untyped nil interface, never a typed-nil *adapter.Store.
	st, err := port.NewStore(context.Background(), nil, "")
	if err == nil {
		t.Fatal("expected NewStore(nil db) to fail")
	}
	if st != nil {
		t.Fatalf("NewStore returned typed-nil non-nil interface: %#v", st)
	}

	// NewCloudRail failure must return an untyped nil interface so StartBotNetwork never panics on rail.Ready().
	rail, err := port.NewCloudRail(context.Background(), nil, nil, &adapter.Store{}, nil, "", "", nil)
	if err == nil {
		t.Fatal("expected NewCloudRail(nil socket) to fail")
	}
	if rail != nil {
		t.Fatalf("NewCloudRail returned typed-nil non-nil interface: %#v", rail)
	}

	// NewCloudRail rejects mismatched store types with an untyped nil rail.
	mismatchRail, err := port.NewCloudRail(context.Background(), nil, nil, fakeBotNetworkStore{}, nil, "", "", nil)
	if err == nil {
		t.Fatal("expected NewCloudRail to reject mismatched BotNetworkStore")
	}
	if mismatchRail != nil {
		t.Fatalf("NewCloudRail returned non-nil interface on store mismatch: %#v", mismatchRail)
	}

	// NewAssistantStore failure must return an untyped nil interface.
	ast, err := port.NewAssistantStore(context.Background(), nil, "", "")
	if err == nil {
		t.Fatal("expected NewAssistantStore(nil db) to fail")
	}
	if ast != nil {
		t.Fatalf("NewAssistantStore returned typed-nil non-nil interface: %#v", ast)
	}

	// NewAssistantSealedSource failure must return an untyped nil interface.
	src, err := port.NewAssistantSealedSource("", "", nil, nil)
	if err == nil {
		t.Fatal("expected NewAssistantSealedSource(empty) to fail")
	}
	if src != nil {
		t.Fatalf("NewAssistantSealedSource returned typed-nil non-nil interface: %#v", src)
	}

	// NewAuthority rejects a mismatched BotNetworkStore instead of constructing a nil-store authority.
	auth, err := port.NewAuthority(nil, fakeBotNetworkStore{}, nil, nil, nil)
	if err == nil {
		t.Fatal("expected NewAuthority to reject mismatched BotNetworkStore")
	}
	if auth != nil {
		t.Fatalf("NewAuthority returned non-nil interface on error: %#v", auth)
	}
}
