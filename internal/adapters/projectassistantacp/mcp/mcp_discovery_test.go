package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type discoveryToolState struct {
	app.NativeTools
	off, available bool
}

func (t discoveryToolState) DiscoveryAvailable(worker bool) bool { return t.available && !worker }
func (discoveryToolState) Discovery(context.Context, app.DiscoveryRequest) (any, error) {
	return nil, errors.New("must not run")
}
func (t discoveryToolState) DiscoveryNotEnabled() bool { return t.off }

func TestDiscoverProjectRefusalSaysThePersonHasNotEnabledIt(t *testing.T) {
	s := &ownedMCPServer{limits: testLimits(), tools: discoveryToolState{off: true}}
	if listed := s.discoveryTools(); len(listed) != 0 {
		t.Fatalf("a disabled tool was listed: %v", listed)
	}
	_, err := s.discoveryTool(t.Context(), discoverProjectTool, json.RawMessage(`{"action":"profile"}`))
	var f *pa.Failure
	if !errors.As(err, &f) || f.Code != pa.ScopeDenied || f.Field != DiscoveryNotEnabledField {
		t.Fatalf("refusal %v", err)
	}
	s.tools = discoveryToolState{}
	if _, err = s.discoveryTool(t.Context(), discoverProjectTool, json.RawMessage(`{}`)); !errors.As(err, &f) || f.Field != "discovery_tool" {
		t.Fatalf("an unavailable tool for another reason: %v", err)
	}
}
