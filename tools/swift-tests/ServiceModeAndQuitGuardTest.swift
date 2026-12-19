import Foundation

@main
struct ServiceModeAndQuitGuardTest {
    static func main() throws {
        try testSyncPlistMatrixAndTypeValidation()
        try testEnsureRunningRetriesAndCancels()
        try testStopServiceOutcomesAndErrors()
        try testServiceLifecycleSerializesStartAndStop()
        testQuitGuardScheduleAndBotContractParsing()
        testQuitGuardUncertainAndUnreachableAndTimeout()
        testQuitGuardMissingTokenIsAsync()
        print("ServiceMode & QuitGuard tests passed")
    }

    private static func makeTempPlist(_ contents: [String: Any]? = nil) throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("clawdline-service-mode-test-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let plist = dir.appendingPathComponent("com.example.clawdline.plist")
        let initial: [String: Any] = contents ?? [
            "Label": "com.example.clawdline",
            "RunAtLoad": true,
            "KeepAlive": true,
            "AbandonProcessGroup": true,
        ]
        let data = try PropertyListSerialization.data(fromPropertyList: initial, format: .xml, options: 0)
        try data.write(to: plist, options: .atomic)
        return plist
    }

    private static func readPlist(_ url: URL) throws -> [String: Any] {
        let data = try Data(contentsOf: url)
        return try PropertyListSerialization.propertyList(from: data, format: nil) as! [String: Any]
    }

    private static func testSyncPlistMatrixAndTypeValidation() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        // Default (keep=false, login=true): RunAtLoad=false, KeepAlive={Crashed:true}.
        let changed1 = try service.syncPlist(keepRunningInBackground: false, launchAtLogin: true)
        precondition(changed1, "expected rewrite from legacy RunAtLoad=true")
        let p1 = try readPlist(plist)
        precondition(service.readRunsAtLoad() == false, "RunAtLoad must be false")
        let ka1 = p1["KeepAlive"] as? [String: Any]
        precondition((ka1?["Crashed"] as? Bool) == true && ka1?.count == 1, "KeepAlive must be Crashed-only")

        // Redundant sync is a no-op.
        let changed2 = try service.syncPlist(keepRunningInBackground: false, launchAtLogin: true)
        precondition(!changed2)

        // keep=true, login=false stays RunAtLoad=false.
        let changed3 = try service.syncPlist(keepRunningInBackground: true, launchAtLogin: false)
        precondition(!changed3)

        // keep=true, login=true sets RunAtLoad=true and KeepAlive=true.
        let changed4 = try service.syncPlist(keepRunningInBackground: true, launchAtLogin: true)
        precondition(changed4)
        precondition(service.readRunsAtLoad() == true)

        // Integer 0 (not CFBoolean false) must be detected as invalid type and rewritten.
        let badPlist = try makeTempPlist([
            "Label": "com.example.clawdline",
            "RunAtLoad": 0,
            "KeepAlive": ["Crashed": true],
        ])
        defer { try? FileManager.default.removeItem(at: badPlist.deletingLastPathComponent()) }
        let badService = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: badPlist
        )
        precondition(badService.readRunsAtLoad() == nil, "integer RunAtLoad must not parse as boolean")
        let badChanged = try badService.syncPlist(keepRunningInBackground: false, launchAtLogin: false)
        precondition(badChanged, "integer RunAtLoad must trigger rewrite to strict CFBoolean")
        precondition(badService.readRunsAtLoad() == false)
    }

    private static func testEnsureRunningRetriesAndCancels() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        // Already running -> single print.
        var calls1: [[String]] = []
        let out1 = service.ensureRunning(timeout: 2, runner: { args, _ in
            calls1.append(args)
            return LaunchctlResult(status: 0, output: "\tpid = 4242\n")
        }, sleep: { _ in })
        precondition(out1 == .running("already running pid 4242"), "out1=\(out1)")
        precondition(calls1 == [["print", "gui/501/com.example.clawdline"]])

        // Retries bootstrap when launchd transiently returns I/O error after bootout.
        var bootAttempts = 0
        let out2 = service.ensureRunning(timeout: 3, runner: { args, _ in
            if args[0] == "print" {
                if bootAttempts >= 2 {
                    return LaunchctlResult(status: 0, output: "state = not running")
                }
                return LaunchctlResult(status: 113, output: "Could not find service")
            }
            if args[0] == "bootstrap" {
                bootAttempts += 1
                if bootAttempts == 1 {
                    return LaunchctlResult(status: 5, output: "Bootstrap failed: 5: Input/output error")
                }
                return LaunchctlResult(status: 0, output: "")
            }
            return LaunchctlResult(status: 0, output: "")
        }, sleep: { _ in })
        precondition(out2 == .running("bootstrapped and kickstarted gui/501/com.example.clawdline"), "out2=\(out2)")
        precondition(bootAttempts == 2, "expected 2 bootstrap attempts, got \(bootAttempts)")

        // Cancellation prevents bootstrap/kickstart from firing.
        var cancelled = true
        var ran = 0
        let out3 = service.ensureRunning(timeout: 2, runner: { _, _ in
            ran += 1
            return LaunchctlResult(status: 0, output: "")
        }, shouldCancel: { cancelled }, sleep: { _ in })
        precondition(out3 == .cancelled && ran == 0, "out3=\(out3) ran=\(ran)")
        cancelled = false
        _ = cancelled
    }

    private static func testStopServiceOutcomesAndErrors() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        // Normal stop waits for PID exit.
        var aliveChecks = 0
        let ok = service.stopService(
            grace: 2,
            runner: { args, _ in
                if args[0] == "print" { return LaunchctlResult(status: 0, output: "\tpid = 9999\n") }
                return LaunchctlResult(status: 0, output: "")
            },
            isProcessAlive: { _ in
                aliveChecks += 1
                return aliveChecks < 3
            },
            sleep: { _ in }
        )
        if case .stopped(let msg) = ok {
            precondition(msg.contains("pid 9999 exited"), "msg=\(msg)")
        } else {
            preconditionFailure("expected .stopped, got \(ok)")
        }

        // I/O errors on print & bootout must report .failed, NEVER "was already stopped".
        let failed = service.stopService(
            grace: 2,
            runner: { _, _ in LaunchctlResult(status: 5, output: "Input/output error") },
            isProcessAlive: { _ in false },
            sleep: { _ in }
        )
        if case .failed(let msg) = failed {
            precondition(msg.contains("bootout"), "msg=\(msg)")
        } else {
            preconditionFailure("expected .failed on I/O error, got \(failed)")
        }

        // PID still alive past deadline reports .stillExiting.
        let still = service.stopService(
            grace: 0.1,
            runner: { args, _ in
                if args[0] == "print" { return LaunchctlResult(status: 0, output: "\tpid = 8888\n") }
                return LaunchctlResult(status: 0, output: "")
            },
            isProcessAlive: { _ in true },
            sleep: { Thread.sleep(forTimeInterval: $0) }
        )
        if case .stillExiting(let msg) = still {
            precondition(msg.contains("8888"), "msg=\(msg)")
        } else {
            preconditionFailure("expected .stillExiting, got \(still)")
        }
    }

    private static func testServiceLifecycleSerializesStartAndStop() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )
        let lifecycle = ServiceLifecycle(service)
        let enteredPrint = DispatchSemaphore(value: 0)
        let releasePrint = DispatchSemaphore(value: 0)
        var startBootstrapped = false
        let startDone = DispatchSemaphore(value: 0)
        var startOutcome: StartServiceOutcome?

        lifecycle.startAsync(timeout: 2, runner: { args, _ in
            if args[0] == "print" {
                enteredPrint.signal()
                _ = releasePrint.wait(timeout: .now() + 2)
                return LaunchctlResult(status: 113, output: "Could not find service")
            }
            if args[0] == "bootstrap" {
                startBootstrapped = true
            }
            return LaunchctlResult(status: 0, output: "")
        }) { outcome in
            startOutcome = outcome
            startDone.signal()
        }

        precondition(enteredPrint.wait(timeout: .now() + 2) == .success)
        DispatchQueue.global().asyncAfter(deadline: .now() + 0.05) {
            releasePrint.signal()
        }
        let stopOutcome = lifecycle.stopBlocking(
            grace: 2,
            runner: { _, _ in LaunchctlResult(status: 113, output: "Could not find service") },
            isProcessAlive: { _ in false },
            sleep: { _ in }
        )
        precondition(startDone.wait(timeout: .now() + 2) == .success)
        precondition(startOutcome == .cancelled, "expected start cancelled, got \(String(describing: startOutcome))")
        precondition(!startBootstrapped, "cancelled startup must never bootstrap after quit begins")
        if case .stopped = stopOutcome {} else {
            preconditionFailure("expected stopOutcome .stopped, got \(stopOutcome)")
        }
    }

    private static func testQuitGuardScheduleAndBotContractParsing() {
        // Real contract shape for GET /v1/orchestrator/schedules with active_runs
        // (including runs whose schedule definition was already deleted).
        let withActiveRuns = Data(#"{"at":1700000000,"active_runs":2,"schedules":[]}"#.utf8)
        precondition(QuitGuard.parseRunningSchedules(from: withActiveRuns) == 2)

        // Legacy daemon without active_runs falls back to non-terminal last_run states.
        let legacySchedules = Data("""
        {
          "at": 1700000000,
          "schedules": [
            {"id": "s1", "last_run": {"task_id": "t1", "state": "briefed"}},
            {"id": "s2", "last_run": {"task_id": "t2", "state": "queued"}},
            {"id": "s3", "last_run": {"task_id": "t3", "state": "success"}},
            {"id": "s4", "last_run": {"task_id": "t4", "state": "cancelled"}}
          ]
        }
        """.utf8)
        precondition(QuitGuard.parseRunningSchedules(from: legacySchedules) == 2)
        precondition(QuitGuard.parseRunningSchedules(from: Data("not json".utf8)) == nil)

        // Real contract shape for GET /v1/project-assistants/status (ProjectAssistantSourcesResponse).
        let botsActive = Data(#"{"contract_version":"project-assistants.v1","active_turns":3,"sources":[{"machine_id":"m1","access":"interactive","state":"online"}]}"#.utf8)
        precondition(QuitGuard.parseActiveBotTurns(from: botsActive) == 3)

        let botsIdle = Data(#"{"contract_version":"project-assistants.v1","sources":[{"machine_id":"m1","access":"interactive","state":"online"}]}"#.utf8)
        precondition(QuitGuard.parseActiveBotTurns(from: botsIdle) == 0)

        // Invalid payload must return nil (uncertain), never 0.
        precondition(QuitGuard.parseActiveBotTurns(from: Data(#"{"error":{"code":"bad_request"}}"#.utf8)) == nil)
    }

    private static func testQuitGuardUncertainAndUnreachableAndTimeout() {
        let home = URL(string: "http://127.0.0.1:7727/")!

        // Case 1: Real contract responses with active schedules + active bots.
        var got1: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: "tok", timeout: 1, fetch: { req, done in
            let path = req.url?.path ?? ""
            if path.contains("schedules") {
                done(.http(200, Data(#"{"at":1,"active_runs":1,"schedules":[]}"#.utf8)))
            } else {
                done(.http(200, Data(#"{"contract_version":"project-assistants.v1","active_turns":2,"sources":[]}"#.utf8)))
            }
        }) { got1 = $0 }
        waitMainUntil { got1 != nil }
        precondition(got1 == ActiveBackgroundWork(runningSchedules: 1, activeBots: 2, schedulesKnown: true, botsKnown: true, daemonUnreachable: false))

        // Case 2: HTTP 503 must be reported as uncertain, never silently 0.
        var got2: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: "tok", timeout: 1, fetch: { _, done in
            done(.http(503, Data(#"{"error":"unavailable"}"#.utf8)))
        }) { got2 = $0 }
        waitMainUntil { got2 != nil }
        precondition(got2?.isUncertain == true && got2?.daemonUnreachable == false, "got2=\(String(describing: got2))")

        // Case 3: Both endpoints transport error -> daemonUnreachable (safe to quit).
        var got3: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: "tok", timeout: 1, fetch: { _, done in
            done(.transportError(URLError(.cannotConnectToHost)))
        }) { got3 = $0 }
        waitMainUntil { got3 != nil }
        precondition(got3?.daemonUnreachable == true && got3?.isUncertain == false, "got3=\(String(describing: got3))")

        // Case 4: Hanging fetch that never calls back still completes at wall-clock deadline.
        var got4: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: "tok", timeout: 0.1, fetch: { _, _ in
            // Deliberately never invokes callback.
        }) { got4 = $0 }
        waitMainUntil(timeout: 1.5) { got4 != nil }
        precondition(got4?.isUncertain == true, "hanging fetch must settle as uncertain at deadline")
    }

    private static func testQuitGuardMissingTokenIsAsync() {
        let home = URL(string: "http://127.0.0.1:7727/")!
        var calledSynchronously = false
        var got: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: nil) { work in
            got = work
        }
        if got != nil {
            calledSynchronously = true
        }
        precondition(!calledSynchronously, "nil token must deliver completion asynchronously after .terminateLater")
        waitMainUntil { got != nil }
        precondition(got?.isUncertain == true)
    }

    private static func waitMainUntil(timeout: TimeInterval = 2, _ condition: () -> Bool) {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition() && Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.01))
        }
        precondition(condition(), "timed out waiting on main run loop")
    }
}
