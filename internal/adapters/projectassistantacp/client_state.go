package projectassistantacp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// clientLifecycle owns the process-bound context, one-shot stop guard, and
// incoming-worker completion signal for one ACP client.
type clientLifecycle struct {
	ctx        context.Context
	cancel     context.CancelFunc
	stop       sync.Once
	workerDone chan struct{}
}

// clientCapabilities holds adapter-declared capabilities and static session
// configuration options established during open/initialize.
type clientCapabilities struct {
	adapterVersion  string
	geminiSettings  string
	extensionFiles  string
	configuration   pa.ConfigurationCatalog
	discovery       bool
	discoveryApply  bool
	remindFiles     bool
	promptImages    bool
	steering        bool
	imageSteering   bool
	hookSteering    bool
	sessionFailures bool
	restartReadOnly bool
}

// clientSessionState tracks session-wide identity, context/compaction tracking,
// instructions, sequence numbering, and terminal failure state.
type clientSessionState struct {
	id                  string
	observedModel       string
	nativeContext       app.NativeContextState
	compaction          *nativeCompaction
	observed            observedCompactions
	openingInstructions string
	scratchDir          string
	discoveryGuidance   string
	failure             error
	cancelled           bool
	sequence            uint64
}

// clientTurnState tracks the in-flight turn's streaming reply segments, trace
// accumulation, and prompt deadline. Callers hold Client.mu.
type clientTurnState struct {
	id           string
	partial      string
	traceSegment pa.Trace
	traceTools   map[string]nativeToolTrace
	// reply segments, as Codync's text segments: a tool call or a new message
	// closes one, and the next starts after a blank line.
	segmentStart  int
	segmentClosed bool
	// answerStart is where the text after the turn's last tool call begins.
	// A new message id, a thought or a plan splits a reply segment but not
	// this answer, which is what a correlated Bot reply carries.
	answerStart    int
	toolSinceText  bool
	toolObserved   bool
	messageID      string
	promptID       string
	promptDeadline time.Time
}

// closeSegment ends the current reply segment, dropping it when it is only
// tool-call markup and dropping a leading control tag. The caller holds Client.mu.
func (t *clientTurnState) closeSegment() {
	if t.segmentStart <= len(t.partial) {
		if seg := withoutControlTag(t.partial[t.segmentStart:]); len(seg) != len(t.partial)-t.segmentStart {
			t.partial = t.partial[:t.segmentStart] + seg
			t.answerStart = min(t.answerStart, len(t.partial))
		}
	}
	if t.segmentStart <= len(t.partial) && toolMarkup.MatchString(strings.TrimSpace(t.partial[t.segmentStart:])) {
		t.partial = strings.TrimRight(t.partial[:t.segmentStart], "\n")
		t.segmentStart = len(t.partial)
		t.answerStart = min(t.answerStart, t.segmentStart)
	}
	t.segmentClosed = false
}

// clientPermissionState holds pending native permission prompts, inbox depth,
// and close serialization.
type clientPermissionState struct {
	answerMu sync.Mutex
	pending  map[string]nativePermission
	inbox    int
	sealed   bool
}

// clientSteerState holds Antigravity hook-based steering server and callbacks.
type clientSteerState struct {
	server    *antigravity.SteerHookServer
	hooksPath string
	puller    func(context.Context) ([]app.PromptRequest, error)
	peer      func(context.Context, int, int) bool
}

// clientMCPState guards the owned loopback MCP server lease and its one-shot
// revocation during cleanup.
type clientMCPState struct {
	mu      sync.Mutex
	owned   *OwnedMCP
	revoked bool
}

func (m *clientMCPState) revoke(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owned == nil || m.revoked {
		return nil
	}
	if m.owned.Revoke == nil {
		return refusal(pa.ExecutionEffectUnknown, "owned_mcp_cleanup")
	}
	if err := m.owned.Revoke(ctx); err != nil {
		return errors.Join(refusal(pa.ExecutionEffectUnknown, "owned_mcp_cleanup"), err)
	}
	m.revoked = true
	return nil
}
