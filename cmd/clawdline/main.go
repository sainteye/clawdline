// Command clawdline is the whole product: one binary that is both the daemon and
// the command line that talks to it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/shellenv"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	"github.com/sainteye/clawdline/internal/daemon/cloudwiring"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// version is what this build honestly is.
//
// A binary from `go install github.com/sainteye/clawdline/cmd/clawdline@vX.Y.Z`
// carries that tag in its build info, and that is the number its user will
// quote and the one Clawdline Cloud is told (`cloud.go`'s StartLogin). A
// hard-coded constant would have every released binary claim the same number
// forever: on 2026-09-21 the repository was published and tagged v0.9.0 while
// every copy of it said `0.0.1-p0`.
//
// A build from a checkout has no module version. It says so, with the revision
// it was built from when Go recorded one, rather than borrowing a release
// number it is not.
var version = buildVersion()

// releaseVersion is the tag a release build stamps in with
// `-ldflags "-X main.releaseVersion=vX.Y.Z"` (tools/release/build.sh). It has
// no initializer on purpose: the linker leaves a variable initialized by a
// call, as `version` is, at whatever the call returns, so a stamp aimed at
// `version` itself was silently dropped and every release said `devel`.
var releaseVersion string

// releaseCommit is stamped by packaging because some Go toolchains omit VCS
// settings in linked worktrees, whose .git entry is a file rather than a directory.
var releaseCommit string

func buildVersion() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return "devel+" + s.Value[:7]
		}
	}
	return "devel"
}

// buildRevision is the packaging commit, or Go's recorded revision for a local build.
func buildRevision() string {
	if releaseCommit != "" {
		return releaseCommit
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

func parseCLIEntry() {
	args, language, err := commandLanguagePrefix(os.Args)
	if err != nil {
		fmt.Fprintln(os.Stderr, cliCopy("entry", "main_usage_clawdline_lang_tag_command_arguments", "usage: clawdline --lang <tag> <command> [arguments]"))
		os.Exit(2)
	}
	os.Args, commandLanguage = args, language
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
}

func openRouterAuthCommand() {
	// Codex invokes this helper with stdout connected to a private pipe.
	info, err := os.Stdout.Stat()
	if len(os.Args) != 3 || err != nil || info.Mode()&os.ModeNamedPipe == 0 || openrouter.Credential(os.Args[2], os.Stdout) != nil {
		os.Exit(1)
	}
}

func main() {
	parseCLIEntry()
	switch os.Args[1] {
	case "bot", "project-assistants":
		botEntryCommand(os.Args[1], os.Args[2:])
	case "openrouter-auth":
		openRouterAuthCommand()
	case "provider":
		os.Exit(providerObserveCommand(context.Background(), os.Args[2:], config.Load().Dir, os.Stdin, os.Stdout, os.Stderr))
	case "serve":
		if err := delegateNamedDaemon(); err != nil {
			fail(err)
		}
		serve()
	case "toolbox":
		toolboxCommand(os.Args[2:])
	case "codegraph":
		codegraphCommand(os.Args[2:])
	case "browser", "computer":
		surfaceCommand(os.Args[1], os.Args[2:])
	case "browser-host":
		browserHostCommand()
	case "doctor":
		if len(os.Args) > 2 && os.Args[2] == "capacity" {
			capacityCommand(os.Args[3:])
			return
		}
		if len(os.Args) == 3 && os.Args[2] == "--json" {
			doctorJSON()
			return
		}
		doctor()
	case "dispatch":
		// The broker's own dispatch, guide §4 in one command. The older
		// skeleton's `dispatch` wrote a second table of tasks; this one writes
		// nothing the broker does not read.
		dispatchCommand(os.Args[2:])
	case "resources":
		resourcesCommand(os.Args[2:])
	case "callback":
		// A wait handed to the daemon: it runs the command and wakes this
		// session when it exits (orchestrator/callback.go).
		callbackCommand(os.Args[2:])
	case "handoff":
		handoffCommand(os.Args[2:])
	case "land", "settle":
		// The older dispatch skeleton's other two commands are gone with it
		// (docs/design-decisions.md D07): they wrote a second table of tasks
		// the broker's claims never saw. Said by name, so a script that still
		// runs one learns where the work went rather than reading a usage line.
		retiredCommand(os.Args[1])
	case "type":
		// Typing straight into a terminal, with nothing recorded: a tool for
		// proving a terminal backend. `send` is the relay a session uses.
		terminalCommand("send", os.Args[2:])
	case "send":
		sendCommand(os.Args[2:])
	case "notify":
		notifyCommand(os.Args[2:])
	case "session":
		sessionCommand(os.Args[2:])
	case "coordinator":
		coordinatorCommand(os.Args[2:])
	case "coordination":
		coordinationCommand(os.Args[2:])
	case "usage", "metrics":
		usageOrMetricsCommand(os.Args[1:])
	case "go-cache":
		// Keep the shared Go build cache under its registered budget
		// (gocache.go); tools/heavy.sh runs it after a native build.
		os.Exit(goCacheCommand(os.Args[2:], os.Stdout, os.Stderr))
	case "heavy":
		// A build or a test suite, after the machine's compile slot and
		// enough memory (heavy.go).
		heavyCommand(os.Args[2:])
	case "tmux":
		// The tmux the daemon runs, on its server: the machine's own, or the
		// one the release carries on Clawdline's socket (tmux.go).
		tmuxCommand(os.Args[2:])
	case "setting":
		settingCommand(os.Args[2:])
	case "playbook":
		playbookCommand(os.Args[2:])
	case "todo":
		todoCommand(os.Args[2:])
	case "note":
		noteCommand(os.Args[2:])
	case "output":
		outputCommand(os.Args[2:])
	case "image":
		imageCommand(os.Args[2:])
	case "secret":
		secretCommand(os.Args[2:])
	case "item":
		itemCommand(os.Args[2:])
	case "landings":
		landingsCommand(os.Args[2:])
	case "leases":
		leasesCommand(os.Args[2:])
	case "session-board":
		sessionBoardCommand(os.Args[2:])
	case "sessions":
		sessionsCommand(os.Args[2:])
	case "assistants":
		readCommand("assistants", "/v1/orchestrator/assistants", os.Args[2:])
	case "guide":
		guideCommand(os.Args[2:])
	case "skill":
		skillCommand(os.Args[2:])
	case "report":
		// A turn's status report, one HTML file on this machine; no daemon.
		reportCommand(os.Args[2:])
	case "squad":
		squadCommand(os.Args[2:])
	case "interrupt":
		terminalCommand("interrupt", os.Args[2:])
	case "close":
		terminalCommand("close", os.Args[2:])
	case "open":
		openCommand(os.Args[2:])
	case "pair":
		pairCommand(os.Args[2:])
	case "devices":
		devicesCommand(os.Args[2:])
	case "cloud":
		cloudCommand(os.Args[2:])
	case "remote":
		remoteCommand(os.Args[2:])
	case "board":
		boardCommand(os.Args[2:])
	case "project":
		projectCommand(os.Args[2:])
	case "memory", "charter":
		// A Project's shared memory, for Claude and Codex alike (memory.go),
		// and its team charter workflow, which a Session changes only on the
		// person's words (charter.go).
		projectRecordCommand(os.Args[1], os.Args[2:])
	case "ops":
		// A Project's Ops documents: files and links (opsdocs.go).
		opsCommand(os.Args[2:])
	case "task":
		taskCommand(os.Args[2:])
	case "webhook":
		// The caller's side of a schedule webhook, from any machine; no
		// daemon needed (webhook_fire.go).
		webhookCommand(os.Args[2:])
	case "setup":
		// Install this release as the per-user service, repair it, or
		// --uninstall it (setup.go). install.sh ends here.
		setupCommand(os.Args[2:])
	case "dev":
		// Run a commit of this checkout in place of the installed release,
		// to test it (dev.go, docs/updates.md).
		devCommand(os.Args[2:])
	case "health":
		// The connection-health watchdog and journal, read from the local
		// daemon with this machine's token (health.go).
		healthCommand(os.Args[2:])
	case "update":
		// Whether this machine trails the cloud's latest build, and on Linux
		// deploying it (update.go, docs/updates.md).
		updateCommand(os.Args[2:])
	case "version", "--version", "-v":
		if len(os.Args) > 2 && os.Args[2] == "--json" {
			// The updater runs a staged binary this way before it switches to
			// it: a binary that cannot even say what it is is never installed.
			_ = json.NewEncoder(os.Stdout).Encode(map[string]string{
				"version": version, "commit": buildRevision(), "os": runtime.GOOS, "arch": runtime.GOARCH})
			return
		}
		fmt.Println(version)
	default:
		usage()
		os.Exit(2)
	}
}

func serve() {
	cfg := config.Load()
	port, err := daemonPort()
	if err != nil {
		fmt.Fprintln(os.Stderr, "clawdline:", err)
		os.Exit(2)
	}
	cfg.Port = port
	// The log goes where it is bounded before anything else is said.
	daemonLog(cfg)
	// A release install's update, before the port and the store: a snapshot
	// a rollback asked for goes back before the store is opened, and a new
	// release that keeps failing its update gives it up here (update.go).
	if !updateBootGuard(cfg.Dir) {
		fmt.Fprintln(os.Stderr, cliCopy("entry", "main_boot_rollback", "clawdline: this release's update was rolled back; the service starts the previous release"))
		os.Exit(1)
	}
	// The port before anything else is done. Everything below writes: the
	// stable binary, the store, the broker's beat, the cloud line. A daemon
	// that loses the port to another one over the same directory must not
	// have done any of that first.
	ln, err := httptransport.Listen(cfg)
	if err != nil {
		refuseHeldPort(cfg.Host, cfg.Port, err)
	}
	// The copy of this binary the skill stub runs (skillfile.ProjectBinary).
	// Off the startup path, and never fatal: without it a session cannot read
	// the guide, which is worth a log line, not a daemon that will not start.
	go projectBinary(cfg.Dir)
	// The persona texts every launch that names one points at, written
	// before anything can launch a session. Never fatal: a session launched
	// without a persona does not need them, and a launch that names one whose
	// file could not be written is explained by this log line.
	if err := app.WritePersonaFiles(cfg.Dir); err != nil {
		log.Printf("personas: %v", err)
	}
	srv, cloud, err := daemon.NewWithCloud(cfg)
	if err != nil {
		refuseToServe(1, err.Error())
	}
	srv.SetVersion(version)
	// An unreadable device file fences startup before any worker starts.
	if err := srv.AuthReady(); err != nil {
		if closeErr := srv.Close(); closeErr != nil {
			log.Print(closeErr)
		}
		refuseToServe(1, err.Error())
	}
	cloudCtx, stopCloud := computerShutdownContext(srv.CloseComputer)
	srv.StartVoiceWork(cloudCtx)
	stopAPIPerformance := startLocalObservability(cloudCtx, srv)
	stopIssueSync := srv.StartIssueSync(cloudCtx)
	if err := srv.BootProjectAssistants(cloudCtx, shellenv.New(owned.Machine{})); err != nil {
		log.Print("project assistants: startup remains fenced; inspect feature status and cleanup")
	}
	stopAntigravityAll := srv.StartAntigravityRuntime(cloudCtx)
	stopOwnedHosts := func() {
		// The feature owns its registered total cleanup deadline. It must
		// stop before any owner can close the shared database.
		if err := srv.StopProjectAssistants(context.Background()); err != nil {
			log.Print("project assistants: shutdown cleanup remains unknown")
		}
		stopAntigravityAll()
	}
	health := startConnectionHealth(cfg.Dir, srv)
	teardown, bindCloudLineStop := newServingTeardown(stopOwnedHosts, stopCloud, func() {
		stopIssueSync()
		stopAPIPerformance()
		stopConnectionHealth(health)
	}, func() {
		if err := srv.Close(); err != nil {
			log.Print(err)
		}
	})
	stopServingOnSignal(teardown)
	ctx := srv.BackgroundContext()
	srv.StartScheduler(ctx)
	// The broker's beat: collect what children wrote, run the two clocks, and
	// keep telling a root its child finished until somebody acknowledges it.
	srv.StartBroker(ctx)
	// Verification rounds depend on the broker's durable task ledger and are
	// therefore supervised only after the broker beat is running.
	srv.StartWorkGateCoordinator(ctx)
	// The push for a session standing on a question nobody has answered; its
	// push is a broker outbox effect, so it starts after the beat.
	srv.StartWaiting(ctx)
	// The capacity register's beat: every bounded thing measured on the same
	// tick, and health red when evidence has nowhere left to go.
	srv.StartCapacity(ctx)
	// The token ledger: transcripts read, a bounded pass a minute, into what
	// each session spent (docs/token-ledger.md).
	srv.StartUsage(ctx)
	// An Ops rename the last daemon stopped in is finished or undone before
	// anything reads the list (docs/ops-documents.md).
	if err := srv.SettleOpsRenames(cloudCtx); err != nil {
		log.Printf("ops: pending renames were not settled: %v", err)
	}
	bindCloudLineStop(startCloudLine(cloudCtx, cfg, srv, cloud))
	err = srv.Serve(ln)
	teardown()
	if err != nil {
		refuseToServe(1, err.Error())
	}
}

// startCloudLine brings up the line to app.clawdline.com, if the settings say
// so.
//
// **Off by default, and a failure here never stops the daemon.** The free
// product does not depend on Cloud (`docs/remote.md` design principle 1), so a
// settings file with a typo in its relay URL, a control plane that is down, or
// a machine that was never enrolled must all leave a working local daemon
// behind. Each of those is recorded where `/v1/cloud/status` can say it, which
// is the difference between a quiet failure and a legible one.
func startLocalObservability(ctx context.Context, srv *daemon.Server) func() {
	stopPerf := srv.StartAPIPerformance(ctx)
	stopRefusals := srv.StartRefusalMetrics(ctx)
	return func() {
		stopRefusals()
		stopPerf()
	}
}

func startCloudLine(ctx context.Context, cfg config.Config, srv *daemon.Server, cloud *cloudhttp.Service) func() {
	ctx, stopAll := context.WithCancel(ctx)
	admit := cloudAdmission(cfg.Dir)
	httptransport.SetCloudUnavailable(cfg.Dir)
	opts := cloudtransport.LinkOptions{
		// Receivers ship first; update admission keeps this off until this
		// executable is accepted and cannot automatically return to v2.0.0.
		ContentKeyRuntime: true,
		Dir:               cfg.Dir,
		ForeignDirs:       foreignDirs(),
		Receipts:          cloud.CloudSessionReceipts(),
		AdmitExecution:    cloud.CloudAdmitExecution,
		Sessions:          srv.CloudSessions,
		SessionsFresh:     srv.CloudSessionsFresh,
		PromptChanges:     srv.CloudPromptChanges(),
		SessionLook:       srv.CloudSessionLook,
		// The daemon's own routes, gate and all. A Cloud request is answered by
		// exactly the handler a paired browser on this machine's own network
		// reaches — one set of permission checks, not two.
		Handler:         srv.Handler(),
		OnRefusal:       srv.RecordCloudRefusal,
		TerminalService: srv.CloudTerminalService,
		TerminalProject: srv.CloudTerminalProject,
		Authorize: func(r *http.Request) {
			local, machine, err := srv.CloudCredentials()
			if err != nil {
				// No credential is the right answer for a daemon that cannot
				// read its own device store: the gate then refuses, which is
				// what it should do.
				return
			}
			cloudtransport.LocalAuthorizer(local, machine)(r)
		},
		Version:  version,
		APILevel: httptransport.APILevel,
		Log:      func(format string, args ...any) { log.Printf(format, args...) },
		// The request queue is the register's `cloud.relay_queue` row.
		QueueDepth:        int(httptransport.CapacityLimit(capacity.CloudRelayQueue)),
		ReadQueueDepth:    int(httptransport.CapacityLimit(capacity.CloudReadQueue)),
		RefusalQueueDepth: int(httptransport.CapacityLimit(capacity.CloudLaneRefusals)),
		// The outbound spool is its four rows: two global, one per wire
		// channel, and the receipt table.
		SpoolRows:         int(httptransport.CapacityLimit(capacity.CloudSpool)),
		SpoolBytes:        int(httptransport.CapacityLimit(capacity.CloudSpoolBytes)),
		SpoolChannelBytes: int(httptransport.CapacityLimit(capacity.CloudSpoolChannelBytes)),
		SpoolReceipts:     int(httptransport.CapacityLimit(capacity.CloudSpoolReceipts)),
		// The lanes and the transport record their phases here; nil when
		// connection-health monitoring is off.
		Health:                srv.ConnectionHealth().Probe(),
		OnTransportGeneration: cloudwiring.BindBotNetwork(srv.StartBotNetwork),
		IsFinalOpenFailure:    cloudwiring.OpenRefusedForGood,
	}
	var mu sync.Mutex
	var currentLink *cloudtransport.Link
	var stop context.CancelFunc
	var done chan struct{}
	var webhooksDone <-chan struct{}
	var botHooksDone <-chan struct{}
	const maxCloudReloadStopSeconds = 15
	stopWait := time.Duration(min(int64(maxCloudReloadStopSeconds), httptransport.CapacityLimit(capacity.CloudReloadStopSeconds))) * time.Second
	reload := func() error {
		mu.Lock()
		defer mu.Unlock()
		// Close peer, enrollment, publisher, and terminal entry points before
		// retiring the previous line or publishing a replacement Link.
		cloud.SetPeerService(nil)
		cloud.SetEnrollment(nil)
		cloud.SetPublishService(nil)
		cloud.SetTerminalService(nil)
		if currentLink != nil {
			currentLink.Retire()
		}
		if stop != nil {
			stop()
			for _, w := range []struct {
				ch   <-chan struct{}
				name string
			}{
				{done, "connection"},
				{webhooksDone, "schedule poller"},
				{botHooksDone, "Bot webhook worker"},
			} {
				if err := waitCloudWorker(w.ch, stopWait, w.name); err != nil {
					return err
				}
			}
			stop, done, webhooksDone, botHooksDone = nil, nil, nil, nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		link, enroll, err := cloudwiring.OpenLink(opts)
		if err != nil {
			currentLink = nil
			httptransport.SetCloudLine(cfg.Dir, nil)
			syncCloudSubsystems(nil, nil, cloud, srv, opts.Log)
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		currentLink = link
		httptransport.SetCloudLine(cfg.Dir, link)
		syncCloudSubsystems(link, enroll, cloud, srv, opts.Log)
		if !link.Enabled() {
			return nil
		}
		if err := link.OpenFailure(); err != nil {
			// The status route explains this line; the gate retries it.
			return cloudLineNotUp{err}
		}
		lineCtx, cancel := context.WithCancel(ctx)
		stop = cancel
		done = make(chan struct{})
		if identity, webhooks, ok := cloudwiring.ScheduleWebhooks(link); ok {
			webhooksDone = srv.StartScheduleWebhooks(lineCtx, identity, webhooks, version)
		}
		if identity, hooks, ok := cloudwiring.BotRoutineHooks(link); ok {
			botHooksDone = srv.StartBotRoutineHooks(lineCtx, identity, hooks)
		}
		finished := done
		go func() {
			defer close(finished)
			if err := link.Run(lineCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("cloud: the line stopped: %v", err)
			}
		}()
		return nil
	}
	gate := &cloudUpdateGate{ctx: ctx, ready: admit, open: reload,
		final: cloudwiring.OpenRefusedForGood, logf: log.Printf}
	cloud.SetCloudReload(gate.reload)
	if err := gate.reload(); err != nil {
		// A malformed setting is loud, but never takes the local daemon down.
		log.Printf("cloud: the line is off: %v", err)
	}
	go func() {
		ticker := time.NewTicker(updater.AppSwapPollSecondsLimit * time.Second)
		defer ticker.Stop()
		gate.resume(ticker.C)
	}()
	return func() {
		stopAll()
		mu.Lock()
		defer mu.Unlock()
		cloud.SetPeerService(nil)
		cloud.SetEnrollment(nil)
		cloud.SetPublishService(nil)
		cloud.SetTerminalService(nil)
		if currentLink != nil {
			currentLink.Retire()
			currentLink = nil
		}
		if stop != nil {
			stop()
		}
		for _, worker := range []<-chan struct{}{done, webhooksDone, botHooksDone} {
			if worker == nil {
				continue
			}
			select {
			case <-worker:
			case <-time.After(stopWait):
				log.Print("cloud: shutdown worker cleanup remains unknown")
			}
		}
	}
}

func waitCloudWorker(ch <-chan struct{}, limit time.Duration, name string) error {
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-time.After(limit):
		return fmt.Errorf("the previous Cloud %s did not stop within %s", name, limit)
	}
}

func syncCloudSubsystems(link *cloudtransport.Link, enroll *cloudwiring.EnrollmentSet, cloud *cloudhttp.Service, srv *daemon.Server, logf func(string, ...any)) {
	if link == nil {
		cloud.SetPeerService(nil)
		cloud.SetEnrollment(nil)
		cloud.SetPublishService(nil)
		cloud.SetTerminalService(nil)
		return
	}
	if link.Enabled() && enroll != nil {
		cloud.SetEnrollment(&cloudhttp.Enrollment{
			Pairing: enroll.Pairing, Identity: enroll.Identity,
			Invites: enroll.Invites, Rekey: enroll.Rekey,
		})
	} else {
		cloud.SetEnrollment(nil)
	}
	if pub := cloudwiring.NewPublisher(link); pub != nil {
		link.SetPublishIngress(pub)
		cloud.SetPublishService(pub)
	} else {
		link.SetPublishIngress(nil)
		cloud.SetPublishService(nil)
	}
	if termSvc := cloudwiring.NewTerminalService(link); termSvc != nil {
		link.SetTerminalIngress(termSvc)
		cloud.SetTerminalService(termSvc)
	} else {
		link.SetTerminalIngress(nil)
		cloud.SetTerminalService(nil)
	}
	if peerSvc := cloudwiring.NewPeerService(link.PeerRuntime(), cloudport.PeerHooks{
		Receipts: cloud.PeerReceipts(), AdmitTarget: srv.AdmitExecutionTarget,
		Execute: cloud.PeerExecute, TaskStartOpen: cloud.PeerTaskStartOpen,
		TaskProject: srv.CloudTerminalProject, Inventory: cloud.PeerInventory,
		TaskMessageNotice: cloud.PeerTaskMessageNotice, TaskNotice: cloud.PeerTaskNotice, Log: logf,
	}); peerSvc != nil {
		link.SetPeerIngress(peerSvc)
		cloud.SetPeerService(peerSvc)
	} else {
		link.SetPeerIngress(nil)
		cloud.SetPeerService(nil)
	}
}

func doctor() {
	cfg := config.Load()
	fmt.Printf(cliCopy("entry", "main_version_s", "version   %s\n"), version)
	// The port the CLI talks to, which is the one setup installed the service
	// on, not the compiled-in default.
	port := cfg.Port
	if p, err := daemonPort(); err == nil {
		port = p
	}
	fmt.Printf(cliCopy("entry", "main_port_d", "port      %d\n"), port)
	fmt.Printf(cliCopy("entry", "main_dir_s", "dir       %s\n"), cfg.Dir)

	st, err := store.Open(cfg.Dir)
	if err != nil {
		fmt.Printf(cliCopy("entry", "main_store_unreadable_v", "store     unreadable: %v\n"), err)
		return
	}
	defer st.Close()
	events, tasks, err := st.Counts(context.Background())
	if err != nil {
		fmt.Printf(cliCopy("entry", "main_store_unreadable_v", "store     unreadable: %v\n"), err)
		return
	}
	fmt.Printf(cliCopy("entry", "main_store_d_events_d_broker_tasks", "store     %d events, %d broker tasks\n"), events, tasks)
}

// retiredCommand answers a command this binary no longer has.
func retiredCommand(name string) {
	fmt.Fprintf(os.Stderr, cliCopy("entry", "main_retired_command", "clawdline %s: retired. Work is dispatched through the broker only — POST /v1/orchestrator/tasks, and a schedule's run goes the same way — and a landing is recorded with POST /v1/orchestrator/tasks/<id>/landing.\n"), name)
	os.Exit(2)
}

// terminalCommand drives one session from the command line. It is the same
// port the daemon uses, so a thing proved here is proved for both.
func terminalCommand(op string, args []string) {
	if len(args) < 1 {
		name := op
		if op == "send" {
			name = "type"
		}
		fmt.Fprintf(os.Stderr, cliCopy("entry", "main_usage_clawdline_s_session_id_text", "usage: clawdline %s <session-id> [text]\n"), name)
		os.Exit(2)
	}
	target := session.Session{ID: args[0], Backend: session.BackendTmux}
	if !strings.HasPrefix(args[0], "%") {
		target.Backend = session.BackendITerm
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var host ports.TerminalHost
	for _, h := range terminal.Hosts() {
		if (target.Backend == session.BackendTmux) == (h.Name() == "tmux") {
			host = h
			break
		}
	}
	if host == nil {
		fmt.Fprintln(os.Stderr, cliCopy("entry", "main_clawdline_no_backend_for", "clawdline: no backend for"), target.Backend)
		os.Exit(1)
	}

	var err error
	switch op {
	case "send":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, cliCopy("entry", "main_clawdline_type_needs_text", "clawdline type needs text"))
			os.Exit(2)
		}
		err = host.Send(ctx, target, strings.Join(args[1:], " "))
	case "interrupt":
		err = host.Interrupt(ctx, target)
	case "close":
		err = host.Close(ctx, target)
	}
	if err != nil {
		// A refusal is reported as itself. Saying "sent" after a failure is the
		// one answer that leaves a caller worse off than saying nothing.
		fmt.Fprintln(os.Stderr, "clawdline:", err)
		os.Exit(1)
	}
	fmt.Printf(cliCopy("entry", "main_s_delivered_to_s", "%s: delivered to %s\n"), op, target.ID)
}

func usage() {
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_usage_with_memory", "usage: clawdline <serve|doctor|guide|skill|report|session|coordinator|usage|heavy|setting|dispatch|callback|handoff|playbook|todo|note|item|send|notify|landings|leases|sessions|assistants|type|interrupt|close|open|pair|devices|cloud|board|project|squad|memory|task|webhook|setup|update|version>"))
	fmt.Fprintln(os.Stderr, "  "+cliCopy("core", "language_option", cliLanguageOptionEnglish))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_squad_help", "  squad <catalog|definition|scopes|settings|save|bind|icon>   private roles, skills and pixel robots; guide squad has a complete example"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_guide_topic_guide_list_the_agent", "  guide [topic] | guide -list   the agent guide this build carries; no daemon needed"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_skill_dual_install", "  skill <install|uninstall>     put this build's skill stub in ~/.claude/skills/clawdline and ~/.agents/skills/clawdline, or put back what was there"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_report_status_file_repo_dir_open", "  report --status <file> [--repo dir] [--open] <commit>…   a turn's status report as one local HTML file; prints its file:// address last"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_session_report_summary_sentence_record_this", "  session report --summary <sentence>   record this session's finished turn: delivered, awaiting approval"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_coordinator_bind_conversation_id_register_this", "  coordinator bind [--conversation id]   register this machine-workspace Session, or rebind an offline role"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_resources", "  resources <list|allocate|publish|plan|apply|pin|measure|admit>   inspect and reclaim registered temporary data"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_coordination_resources", "  coordination <status|pause|observed|safe|wake|resumed|retry|run>   coordinate Session resources and safe pauses"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_usage_session_c_task_id_item", "  usage [--session c | --task id | --item id] [--json]   what it spent, by category; this session's own by default"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_update_release_help", "  update [--apply [--version vX.Y.Z] [--force]] [--json] [--port n]   check or install a release; exit 0 current, 10 newer, 3 unknown"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "metrics.main_help", "  metrics work [--days N | --since RFC3339] [--json]   observed Bot handoffs, time to launch, and interruptions"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_setup_help", "  setup [--headless] [--no-app] [--no-autostart] [--port n] [--uninstall [--purge]]   install this release as the per-user service; --help says more"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_tmux_args_which", "  tmux <args…> | tmux which    the tmux this daemon runs, on its own server: this machine's, or the one this release carries"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_heavy_reason_r_command_run_a", "  heavy [--reason r] -- <command…>   run a build or test suite after the machine's compile slot and enough memory"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_setting_with_auto_apply", "  setting <get|set> <key> <value>   product_language, update_auto_apply, planning_gate, verify_gate, or claude_auto_compact_window"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_dispatch_title_t_claims_a_b", "  dispatch --title <t> --claims a,b < brief   dispatch an owned child: task.json, inventory and POST in one step"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_callback_title_t_command_run_a", "  callback --title <t> -- <command…>   run a command under the daemon and end the turn; its exit wakes this session"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_handoff_summary_file_check_hand_this", "  handoff --summary <file> [--check]   hand this Session's work to a fresh Session at a milestone, with a bounded summary"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_todo_add_list_done_this_session", "  todo <add|list|done>          this session's own to-dos, added only when the person asks"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_playbook", "  playbook <list|create|edit|delete>   manage saved launch messages; guide project has examples"))
	fmt.Fprintln(os.Stderr, cliCopy("opsdocs", "main_ops", "  ops <list|read|add-link|resolve>   a Project's Ops documents and links; guide project has examples"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_note_create_post_a_human_intervention", "  note create                   post a human intervention to one Session"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_secret_run", "  secret run <note-id> -- <command> [args...]   feed a one-time Secret Handoff to a tool"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_item_add_claim_name_child_assign", "  item <add|claim|name|child|assign|show|steps|step-add|step-done|doc|phase>   Board items, a Root's own name, steps, documents and phase"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_send_to_terminal_text_relay_a", "  send --to <terminal> [text…]  relay a message into another session's composer"))
	fmt.Fprintln(os.Stderr, cliCopy("bot", "main_help", "  bot <list|show|create|rename|hide|unhide|delete>   manage Bots on this machine"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_send_to_bot", "  send --list-bots | send --bot <id> [text…]  find or message a Bot on this machine"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_notify_title_t_body_b_push", "  notify --title <t> --body <b>   push a notification to the person"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_landings_assistants_every_landing_still_owed", "  landings | assistants         every landing still owed (--work-id: every landing recorded for one item); what each assistant's account has left"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_leases_sessions_json_who_holds_or", "  leases | sessions [--json]    who holds or waits for each lease; the Sessions a send or wait can name (handoff always opens a new Session)"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_type_session_id_text_type_straight", "  type <session-id> <text>      type straight into a terminal, recording nothing (for testing a backend)"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_doctor_capacity_drill_audit_security_fill", "  doctor capacity --drill audit.security   fill a row on purpose, in a throwaway directory, and see it say so"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_open_print_sign_a_browser_in", "  open [--print]   sign a browser in with permission to read and send"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_pair_watch_show_the_code_when", "  pair [--watch]            show the code when a device asks to pair"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_devices_revoke_id_the_browsers_and", "  devices [revoke <id>]     the browsers and devices signed in to this machine directly; revoke one"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_health_status_events_trace_export_history", "  health <status|events|trace|export|history>   this machine's connection-health watchdog, journal, saved history and Cloud upload; local only"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_cloud_status_on_off_login_connect", "  cloud <status|on|off|login|connect>   the line to app.clawdline.com; off by default"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_remote_agent_tasks", "  remote <machines|dispatch|show|send|finish|ack|retry>   work with a paired Agent on another machine"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_board_tracks_rows_json_the_old", "  board tracks [--rows] [--json]   the old cards on the three tracks, read-only"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_project_add_remove_list_explicitly_keep", "  project <add|remove|list>    explicitly keep directories in the session-start list"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_project_unify_apply_check_dir_one", "  project unify [--apply|--check] [dir]   one rules file and one skills directory for Claude and Codex; --check exits 0 unified, 1 drifting, 3 unknown"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_memory_shared_project", "  memory <list|show|add|update|forget|import>   the Project's shared memory, one store for Claude and Codex"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_charter_workflow", "  charter workflow <show|set>   the Project's team workflow; set it only when the person asked"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_accept_port_n_task_dir", "  task accept [--port n] <task dir>   a child signing for its briefing using the local task credential"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_finish_port_n_task_dir", "  task finish [--port n] <task dir>   a child's result, validated and put in place; no node needed"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_show_json_task_id_one", "  task show [--json] <task id>        one child task, compactly: state, summary, leftovers, landing; reading a finished one closes its notice"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_wait_task_id_timeout_9m", "  task wait <task id>… [--timeout 9m] [--any]   wait for children to finish, show each and close its notice; exit 0 ok, 1 failed, 3 timed out, 4 unreadable"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_ack_task_id_notice_id", "  task ack <task id> <notice id>      close a completion notice by hand; rarely needed"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_task_land_task_id_state_target", "  task land <task id> <state> [--target b --commit c]   record a landing a merge does not record by itself"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "main_webhook_fire_url_file_p_deliver", "  webhook fire [--url-file p] [--deliver-within 60s] [--timeout 60m] [--no-wait]   start a schedule through its webhook URL (from --url-file or CLAWDLINE_WEBHOOK_URL) and wait for its outcome; no daemon needed"))
}
