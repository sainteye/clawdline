// Package daemon is the composition root that wires concrete platform adapters
// into the HTTP transport Server without internal/transport/http importing them.
package daemon

import (
	"context"
	"os"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/adapters/bootid"
	"github.com/sainteye/clawdline/internal/adapters/clauderemote"
	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	browserhttp "github.com/sainteye/clawdline/internal/daemon/browser"
	computerhttp "github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/projectassistants"
	scheduleshttp "github.com/sainteye/clawdline/internal/daemon/schedules"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/voicecopilot"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// New constructs a fully wired daemon HTTP Server for production use.
// Callers may append extra httptransport.Option values to override individual ports in tests.
func New(cfg config.Config, opts ...httptransport.Option) (*httptransport.Server, error) {
	home, _ := os.UserHomeDir()
	quotas := NewQuotaReader(home)
	comp := computerhttp.New(computerhttp.Options{StateDir: cfg.Dir})
	sched := scheduleshttp.New(scheduleshttp.Options{StateDir: cfg.Dir})
	squads := squadhttp.New(squadhttp.Options{})
	voice := voicecopilot.New(voicecopilot.Options{StateDir: cfg.Dir})
	browser := browserhttp.New(cfg)
	bots := projectassistants.New(cfg)
	reports := NewTurnReportAdapter()
	base := []httptransport.Option{
		httptransport.WithRouteModule(bots),
		httptransport.WithProjectAssistantRuntime(bots),
		httptransport.WithCapacityArea("projectassistant", bots.CapacityMeasures),
		httptransport.WithBackgroundHook(bots.MaintainRuntime),
		httptransport.WithCloseHook(bots.Close),
		httptransport.WithRouteModule(sched),
		httptransport.WithScheduleService(sched),
		httptransport.WithBackgroundHook(sched.RunScheduler),
		httptransport.WithDiagnosticsHook(sched.PopulateDiagnostics),
		httptransport.WithRouteModule(comp),
		httptransport.WithComputerService(comp),
		httptransport.WithCloseHook(comp.Close),
		httptransport.WithRouteModule(squads),
		httptransport.WithCapacityArea("squad", squads.CapacityMeasures),
		httptransport.WithCapacityArea("squadpackage", squads.PackageCapacityMeasures),
		httptransport.WithRouteModule(voice),
		httptransport.WithSessionRecapMode(voice.SessionRecapMode),
		httptransport.WithVoiceWorkStart(voice.StartVoiceWork),
		httptransport.WithArtifactCapacityMeasures(voice.CapacityMeasures),
		httptransport.WithRouteModule(browser),
		httptransport.WithBrowserService(browser),
		httptransport.WithCapacityArea("browser", browser.CapacityMeasures),
		httptransport.WithBackgroundHook(browser.StartBrowserUpkeep),
		httptransport.WithClaudeRemote(clauderemote.New()),
		httptransport.WithBootID(bootid.Read),
		httptransport.WithDesktopCapabilities(func(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
			return desktop.New(pasteboardAvailable).Capabilities(ctx)
		}),
		httptransport.WithTreeBytes(gocache.TreeBytes),
		httptransport.WithSubagents(subagents.New(home)),
		httptransport.WithMachineUsage(NewMachineUsageAdapter()),
		httptransport.WithDoctor(NewDoctorAdapter(cfg.Dir)),
		httptransport.WithJira(NewJiraAdapter(cfg.Dir)),
		httptransport.WithCodeGraph(NewCodeGraphFactory(cfg.Dir)),
		httptransport.WithOpsDocs(NewOpsDocsFactory()),
		httptransport.WithSkillInstaller(NewSkillInstallAdapter(cfg.Dir)),
		httptransport.WithTurnReports(reports),
		httptransport.WithSkillMenu(NewSkillMenuAdapter()),
		httptransport.WithQuotaReader(quotas),
		httptransport.WithAPIPerformanceStore(apiperfstore.Open),
		httptransport.WithRefusalMetricsStore(refusalmetricsstore.Open),
		httptransport.WithProjectSync(newProjectSyncFactory()),
		httptransport.WithProjectLinks(newProjectLinksAdapter()),
		httptransport.WithUpdateChecker(func(webRoot string) httptransport.UpdateCheckerPort {
			return updatecheck.New(webRoot)
		}),
	}
	base = append(base, opts...)
	srv, err := httptransport.New(cfg, base...)
	if err != nil {
		return nil, err
	}
	bots.BindRuntime(projectassistants.Runtime{
		Store: srv.Store(), Broker: srv.BrowserBroker(), Icons: srv.ProjectIcons(), Thumbs: srv.ArtifactThumbnails(),
		Memory: srv.ProjectMemory(), Quotas: srv.QuotaReader(), Browser: srv.BrowserRuntime(), Computer: srv.ComputerRuntime(), TurnReports: srv.TurnReports(),
		FreshReading: srv.FreshReading, RecentPlaces: srv.RecentProjectPlaces, ProjectRegistry: srv.ProjectRegistry, SquadCatalog: srv.SquadCatalog,
		OwnedAgent: srv.OwnedAgent, ModelOffered: srv.ModelOffered, ReleaseStatus: srv.ReleaseStatus,
		CountCloudHook: srv.CountCloudRoutineHook,
	})
	sched.BindRuntime(srv.ScheduleRuntime())
	comp.BindRuntime(srv.LiveSession, bots.CloudAccountID, bots.ComputerBotPolicy)
	squads.BindRuntime(squadhttp.Options{
		Core:      srv.SquadCore(),
		Reading:   srv.Reading,
		Receipted: srv.Receipted,
		RunIntent: srv.RunIntent,
		DraftRole: srv.RoleDrafter(),
	})
	voice.BindRuntime(voicecopilot.Runtime{
		Store:              srv.Store(),
		Sessions:           srv.ServeSessions,
		Transcript:         srv.ServeTranscript,
		FindSession:        srv.FindSession,
		FindSessionForRead: srv.FindSessionForRead,
		TaskRecord:         srv.ReadTaskRecord,
		TodoConversation:   srv.FindTodoConversation,
		WorkSystem:         srv.WorkSystem,
		Recaps:             srv.SessionRecaps(),
		ProjectPaths:       srv.ProjectPaths,
		GitHubConnection:   srv.GitHubConnection,
	})
	browser.BindRuntime(browserhttp.Runtime{
		Broker:    srv.BrowserBroker(),
		BotTarget: bots.ResolveBrowserBotTarget,
		OwnerBot:  bots.BrowserOwnerBot,
	})
	return srv, nil
}
