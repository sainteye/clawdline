package capacity

import (
	"github.com/sainteye/clawdline/internal/domain/copilot"
	"github.com/sainteye/clawdline/internal/domain/projectsync"
)

// Shared HTTP and Cloud request-body byte ceilings so internal/transport/http,
// internal/app/cloudops, and the capacity register enforce one definition per route family.
const (
	// AuthBodyBytes bounds /v1/auth/* and /v1/push/* bodies.
	AuthBodyBytes = 64 << 10
	// SnippetBodyBytes bounds /v1/snippets* JSON bodies.
	SnippetBodyBytes = 64 << 10
	// ScheduleBodyBytes bounds /v1/orchestrator/schedules* JSON bodies.
	ScheduleBodyBytes = 256 << 10
	// DefaultModelsBodyBytes bounds /v1/settings* and small settings/board JSON bodies.
	DefaultModelsBodyBytes = 64 << 10
	// CopilotLiveBodyBytes bounds /v1/voice/copilot-live WebRTC offer + instructions JSON.
	CopilotLiveBodyBytes = copilot.MaxLiveSDPBytes + copilot.MaxLiveInstructionsBytes + 4096
	// WorkV2BodyBytes bounds /v1/work/v2/* JSON request bodies.
	WorkV2BodyBytes = 96 << 10
	// WorkV2ImageBodyBytes bounds /v1/work/v2/*/images reference-image upload bodies.
	WorkV2ImageBodyBytes = 18 << 20
	// ProjectSyncBodyBytes bounds /v1/project-sync/* entry bodies.
	ProjectSyncBodyBytes = projectsync.MaxEntryBytes
)
