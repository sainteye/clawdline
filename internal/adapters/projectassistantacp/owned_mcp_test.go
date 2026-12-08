package projectassistantacp

import (
	"context"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestOwnedMCPAcceptsOnlyLoopbackDescriptor(t *testing.T) {
	good := OwnedMCP{Fence: testFence(), URL: "http://127.0.0.1:12345/mcp", BearerToken: "owned", Revoke: func(context.Context) error { return nil }}
	if err := good.validate(testFence()); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"https://127.0.0.1:12345/mcp", "http://localhost:12345/mcp", "http://192.0.2.1:12345/mcp", "http://user@127.0.0.1:12345/mcp", "http://127.0.0.1/mcp", "http://127.0.0.1:12345/mcp?token=hidden"} {
		bad := good
		bad.URL = endpoint
		if err := bad.validate(testFence()); err == nil {
			t.Fatal("unowned endpoint", endpoint)
		}
	}
	bad := good
	bad.Fence.Generation++
	if err := bad.validate(testFence()); pa.Code(err) != pa.StaleGeneration {
		t.Fatal(err)
	}
	bad = good
	bad.BearerToken = "owned\r\nX-Other: value"
	if err := bad.validate(testFence()); err == nil {
		t.Fatal("header injection")
	}
}
