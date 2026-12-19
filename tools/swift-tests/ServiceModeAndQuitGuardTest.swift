import Foundation

@main
struct ServiceModeAndQuitGuardTest {
    static func main() throws {
        try testSyncPlistMatrix()
        try testEnsureRunningCases()
        try testStopServiceWaitsForPIDExit()
        testQuitGuardScheduleParsing()
        testQuitGuardBotParsing()
        testQuitGuardAsyncAggregation()
        print("ServiceMode & QuitGuard tests passed")
    }

    private static func makeTempPlist() throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("clawdline-service-mode-test-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let plist = dir.appendingPathComponent("com.example.clawdline.plist")
        let initial: [String: Any] = [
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

    private static func testSyncPlistMatrix() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        // Default (keep=false, login=true): LaunchAgent must NOT RunAtLoad or KeepAlive=true.
        let changed1 = try service.syncPlist(keepRunningInBackground: false, launchAtLogin: true)
        precondition(changed1, "expected rewrite from legacy RunAtLoad=true")
        let p1 = try readPlist(plist)
        precondition((p1["RunAtLoad"] as? Bool) == false, "RunAtLoad must be false when background mode is off")
        let ka1 = p1["KeepAlive"] as? [String: Any]
        precondition((ka1?["Crashed"] as? Bool) == true && ka1?.count == 1, "KeepAlive must be Crashed-only")

        // Second sync with same values is a no-op.
        let changed2 = try service.syncPlist(keepRunningInBackground: false, launchAtLogin: true)
        precondition(!changed2, "redundant sync should not rewrite plist")

        // keep=true, login=false: still RunAtLoad=false and KeepAlive={Crashed:true}.
        let changed3 = try service.syncPlist(keepRunningInBackground: true, launchAtLogin: false)
        precondition(!changed3, "keep=true with login=false keeps RunAtLoad=false")

        // keep=true, login=true: RunAtLoad=true and KeepAlive=true.
        let changed4 = try service.syncPlist(keepRunningInBackground: true, launchAtLogin: true)
        precondition(changed4, "expected rewrite when both keep and login are enabled")
        let p4 = try readPlist(plist)
        precondition((p4["RunAtLoad"] as? Bool) == true, "RunAtLoad must be true")
        precondition((p4["KeepAlive"] as? Bool) == true, "KeepAlive must be true")
    }

    private static func testEnsureRunningCases() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        // Case 1: Already running with a PID -> no bootstrap or kickstart.
        var calls1: [[String]] = []
        let out1 = service.ensureRunning(runner: { args in
            calls1.append(args)
            return LaunchctlResult(status: 0, output: "gui/501/com.example.clawdline = {\n\tpid = 4242\n}")
        }, sleep: { _ in })
        precondition(out1.contains("4242"), "unexpected already running message: \(out1)")
        precondition(calls1 == [["print", "gui/501/com.example.clawdline"]], "calls1=\(calls1)")

        // Case 2: Loaded but stopped -> kickstart only.
        var calls2: [[String]] = []
        let out2 = service.ensureRunning(runner: { args in
            calls2.append(args)
            if args[0] == "print" {
                return LaunchctlResult(status: 0, output: "gui/501/com.example.clawdline = {\n\tstate = not running\n}")
            }
            return LaunchctlResult(status: 0, output: "")
        }, sleep: { _ in })
        precondition(out2.contains("kickstarted"), "unexpected loaded-stopped message: \(out2)")
        precondition(calls2 == [
            ["print", "gui/501/com.example.clawdline"],
            ["kickstart", "gui/501/com.example.clawdline"],
        ], "calls2=\(calls2)")

        // Case 3: Not loaded -> bootstrap then kickstart.
        var calls3: [[String]] = []
        var printCount = 0
        let out3 = service.ensureRunning(runner: { args in
            calls3.append(args)
            if args[0] == "print" {
                printCount += 1
                if printCount == 1 {
                    return LaunchctlResult(status: 113, output: "Could not find service")
                }
                return LaunchctlResult(status: 0, output: "state = not running")
            }
            return LaunchctlResult(status: 0, output: "")
        }, sleep: { _ in })
        precondition(out3.contains("bootstrapped and kickstarted"), "unexpected unloaded message: \(out3)")
        precondition(calls3 == [
            ["print", "gui/501/com.example.clawdline"],
            ["bootstrap", "gui/501", plist.path],
            ["print", "gui/501/com.example.clawdline"],
            ["kickstart", "gui/501/com.example.clawdline"],
        ], "calls3=\(calls3)")
    }

    private static func testStopServiceWaitsForPIDExit() throws {
        let plist = try makeTempPlist()
        defer { try? FileManager.default.removeItem(at: plist.deletingLastPathComponent()) }
        let service = ServiceMode(
            supervisor: "launchd",
            name: "com.example.clawdline",
            domain: "gui/501",
            port: 17727,
            file: plist
        )

        var calls: [[String]] = []
        var aliveChecks = 0
        let outcome = service.stopService(
            grace: 2,
            runner: { args in
                calls.append(args)
                if args[0] == "print" {
                    return LaunchctlResult(status: 0, output: "\tpid = 9999\n")
                }
                return LaunchctlResult(status: 0, output: "")
            },
            isProcessAlive: { pid in
                precondition(pid == 9999)
                aliveChecks += 1
                return aliveChecks < 3
            },
            sleep: { _ in }
        )
        precondition(outcome.contains("pid 9999 exited"), "unexpected stopService outcome: \(outcome)")
        precondition(calls == [
            ["print", "gui/501/com.example.clawdline"],
            ["bootout", "gui/501/com.example.clawdline"],
        ], "calls=\(calls)")
        // Plist must also have been synced to RunAtLoad=false so reboot won't restart it.
        let p = try readPlist(plist)
        precondition((p["RunAtLoad"] as? Bool) == false, "stopService must ensure RunAtLoad=false")
    }

    private static func testQuitGuardScheduleParsing() {
        let json = """
        {
          "schedules": [
            {"id": "s1", "last_run": {"task_id": "t1", "state": "running"}},
            {"id": "s2", "last_run": {"task_id": "t2", "state": "queued"}},
            {"id": "s3", "last_run": {"task_id": "t3", "state": "success"}},
            {"id": "s4", "last_run": {"task_id": "t4", "state": "failure"}},
            {"id": "s5", "last_run": {"task_id": "t5", "state": "cancelled"}},
            {"id": "s6"}
          ]
        }
        """
        let count = QuitGuard.parseRunningSchedules(from: Data(json.utf8))
        precondition(count == 2, "expected 2 running schedules, got \(count)")
        precondition(QuitGuard.parseRunningSchedules(from: Data("not json".utf8)) == 0)
    }

    private static func testQuitGuardBotParsing() {
        let json = """
        {
          "bots": [
            {"status": "idle", "background_work": {"working": 0, "waiting": 0, "needs_input": 0}},
            {"status": "working", "background_work": {"working": 0, "waiting": 0, "needs_input": 0}},
            {"status": "idle", "background_work": {"working": 2, "waiting": 1, "needs_input": 0}},
            {"status": "needsInput"}
          ]
        }
        """
        let count = QuitGuard.parseWorkingBots(from: Data(json.utf8))
        precondition(count == 3, "expected 3 active bot tasks (1 main + 2 background), got \(count)")
        precondition(QuitGuard.parseWorkingBots(from: Data("{}".utf8)) == 0)
    }

    private static func testQuitGuardAsyncAggregation() {
        let home = URL(string: "http://127.0.0.1:7727/")!
        let schedulesData = Data(#"{"schedules":[{"id":"s1","last_run":{"state":"running"}}]}"#.utf8)
        let botsData = Data(#"{"bots":[{"status":"idle","background_work":{"working":1}}]}"#.utf8)
        var got: ActiveBackgroundWork?
        QuitGuard.checkActiveWork(base: home, token: "tok", fetch: { request, done in
            let path = request.url?.path ?? ""
            let resp = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!
            if path.contains("schedules") {
                done(schedulesData, resp)
            } else {
                done(botsData, resp)
            }
        }, completion: { work in
            got = work
        })
        let deadline = Date().addingTimeInterval(2)
        while got == nil && Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        }
        precondition(got == ActiveBackgroundWork(runningSchedules: 1, workingBots: 1), "got=\(String(describing: got))")
    }
}
