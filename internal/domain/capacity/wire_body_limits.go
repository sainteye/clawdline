package capacity

import (
	"github.com/sainteye/clawdline/internal/domain/copilot"
	"github.com/sainteye/clawdline/internal/domain/projectsync"
)

// Shared HTTP and Cloud request-body byte ceilings so internal/transport/http
// and internal/app/cloudops enforce one definition per route family.
const (
	AuthBodyBytes          = 64 << 10
	SnippetBodyBytes       = 64 << 10
	ScheduleBodyBytes      = 256 << 10
	DefaultModelsBodyBytes = 64 << 10
	CopilotLiveBodyBytes   = copilot.MaxLiveSDPBytes + copilot.MaxLiveInstructionsBytes + 4096
	WorkV2BodyBytes        = 96 << 10
	WorkV2ImageBodyBytes   = 18 << 20
	ProjectSyncBodyBytes   = projectsync.MaxEntryBytes
)
