package projectassistantacp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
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

func TestClientOpenMCPSharesRPCSlotsAndNotifiesRefusalObserver(t *testing.T) {
	l := testLimits()
	c := &Client{l: l, rpcSlots: make(chan struct{}, l.RPCPending)}
	fence := testFence()
	lease, err := c.openMCP(context.Background(), app.OpenRequest{
		Bot:     pa.Bot{Key: fence.Key},
		Binding: pa.ExecutionBinding{Fence: fence},
		Tools:   noopNativeTools{},
	})
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := lease.Revoke(ctx); err != nil {
			t.Error(err)
		}
		httpClient.CloseIdleConnections()
	})

	post := func(body string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, lease.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+lease.BearerToken)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}

	// Verify Client.openMCP wires Client.rpcSlots directly to the owned MCP server.
	for range l.RPCPending {
		c.rpcSlots <- struct{}{}
	}
	code, b := post(`{}`)
	if code != http.StatusServiceUnavailable || !bytes.Contains(b, []byte(string(pa.CapacityFull))) {
		t.Fatalf("expected shared rpcSlots saturation to answer 503 CapacityFull, got %d %s", code, b)
	}
	for range l.RPCPending {
		<-c.rpcSlots
	}

	// Verify Client.openMCP wires OnToolRefusal to RegisterToolRefusalObserver end-to-end.
	if code, b = post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`); code != 200 {
		t.Fatalf("initialize: %d %s", code, b)
	}
	if code, b = post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("ready: %d %s", code, b)
	}

	type observedRefusal struct {
		botID, tool, code, field string
	}
	var got []observedRefusal
	unregister := RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		got = append(got, observedRefusal{botID: botID, tool: tool, code: code, field: field})
	})
	defer unregister()

	code, b = post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"secret_probe_tool","arguments":{}}}`)
	if code != 200 || !bytes.Contains(b, []byte(`"isError":true`)) {
		t.Fatalf("unknown tool call: %d %s", code, b)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 observed refusal through Client.openMCP wiring, got %d: %+v", len(got), got)
	}
	if got[0].botID != fence.Key.BotID || got[0].tool != "(unknown_tool)" || got[0].code != string(pa.Unsupported) || got[0].field != "mcp_tool" {
		t.Fatalf("unexpected refusal metadata: %+v", got[0])
	}
}
