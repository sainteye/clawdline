// Service mode: the daemon runs through this user's LaunchAgent at the fixed
// service executable path so macOS privacy attribution and the updater keep
// one stable identity.
//
// `clawdline setup` installs the LaunchAgent and writes
// `<state dir>/service.json` (internal/adapters/install `ServiceFile`). When
// that file is present the shell never starts the daemon inside its own app
// bundle — two daemons would race for the port — and instead manages the
// LaunchAgent directly:
//
// - By default (`keep_running_in_background == false`), the LaunchAgent follows
//   the app's lifecycle: launching the app starts it if stopped, and quitting
//   the app stops it cleanly (`launchctl bootout`) so scheduled tasks and Bots
//   do not keep running behind a closed app.
// - When the person explicitly turns `keep_running_in_background` on, quitting
//   the app leaves the LaunchAgent running.
import Darwin
import Foundation

struct LaunchctlResult {
    let status: Int32
    let output: String
}

typealias LaunchctlRunner = ([String]) -> LaunchctlResult

func defaultLaunchctlRunner(_ arguments: [String]) -> LaunchctlResult {
    let task = Process()
    task.executableURL = URL(fileURLWithPath: "/bin/launchctl")
    task.arguments = arguments
    let pipe = Pipe()
    task.standardOutput = pipe
    task.standardError = pipe
    do {
        try task.run()
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        task.waitUntilExit()
        let output = String(data: data, encoding: .utf8) ?? ""
        return LaunchctlResult(status: task.terminationStatus, output: output)
    } catch {
        return LaunchctlResult(status: -1, output: error.localizedDescription)
    }
}

func defaultProcessAlive(_ pid: Int32) -> Bool {
    guard pid > 0 else { return false }
    if kill(pid, 0) == 0 { return true }
    return errno == EPERM
}

struct ServiceMode {
    /// "launchd"; a service.json naming anything else is not this host's.
    let supervisor: String
    /// The LaunchAgent's label.
    let name: String
    /// The launchd domain, such as "gui/501".
    let domain: String
    let port: Int
    /// The plist setup wrote.
    let file: URL

    var target: String { "\(domain)/\(name)" }

    static var fileURL: URL { NextConfig.directory.appendingPathComponent("service.json") }

    /// The state directory's service.json, or nil when the daemon is not
    /// installed as a service. A file that cannot be read is logged and taken
    /// as absent: the shell then starts its own daemon, which finds the port
    /// held if a service is running after all, and says so.
    static func load() -> ServiceMode? {
        guard let data = try? Data(contentsOf: fileURL) else { return nil }
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let supervisor = obj["supervisor"] as? String, supervisor == "launchd",
              let name = obj["name"] as? String, !name.isEmpty,
              let port = obj["port"] as? Int, port > 0 else {
            shellLog("service mode: \(fileURL.path) is not a launchd service file; ignoring it")
            return nil
        }
        let domain: String
        if let rawDomain = obj["domain"] as? String, !rawDomain.isEmpty {
            domain = rawDomain
        } else {
            domain = "gui/\(getuid())"
        }
        let file: URL
        if let path = obj["file"] as? String, !path.isEmpty {
            file = URL(fileURLWithPath: path)
        } else {
            file = FileManager.default.homeDirectoryForCurrentUser
                .appendingPathComponent("Library/LaunchAgents/\(name).plist")
        }
        return ServiceMode(supervisor: supervisor, name: name, domain: domain, port: port, file: file)
    }

    private func plist() -> [String: Any]? {
        guard let data = try? Data(contentsOf: file) else { return nil }
        return (try? PropertyListSerialization.propertyList(from: data, format: nil)) as? [String: Any]
    }

    /// Whether the LaunchAgent starts at login.
    var runsAtLoad: Bool { (plist()?["RunAtLoad"] as? Bool) ?? false }

    /// Synchronize the LaunchAgent plist with the app's background and login
    /// preferences. Only writes when the desired RunAtLoad / KeepAlive differs
    /// from disk.
    ///
    /// - When both `keepRunningInBackground` and `launchAtLogin` are on:
    ///   `RunAtLoad = true`, `KeepAlive = true`.
    /// - Otherwise (including the default `keepRunningInBackground == false`):
    ///   `RunAtLoad = false`, `KeepAlive = { Crashed: true }`, so launchd
    ///   never starts the service at login behind the app's back and never
    ///   restarts it after a clean stop.
    @discardableResult
    func syncPlist(keepRunningInBackground: Bool, launchAtLogin: Bool) throws -> Bool {
        let autostart = keepRunningInBackground && launchAtLogin
        guard var dict = plist() else {
            throw NSError(domain: "ServiceMode", code: 1,
                          userInfo: [NSLocalizedDescriptionKey: "\(file.path) cannot be read"])
        }
        let currentRunAtLoad = (dict["RunAtLoad"] as? Bool) ?? false
        let currentKeepAliveMatches: Bool
        if autostart {
            currentKeepAliveMatches = (dict["KeepAlive"] as? Bool) == true
        } else if let ka = dict["KeepAlive"] as? [String: Any],
                  ka.count == 1,
                  (ka["Crashed"] as? Bool) == true {
            currentKeepAliveMatches = true
        } else {
            currentKeepAliveMatches = false
        }
        if currentRunAtLoad == autostart && currentKeepAliveMatches {
            return false
        }
        dict["RunAtLoad"] = autostart
        dict["KeepAlive"] = autostart ? true as Any : ["Crashed": true] as Any
        let data = try PropertyListSerialization.data(fromPropertyList: dict, format: .xml, options: 0)
        try data.write(to: file, options: .atomic)
        return true
    }

    /// Turn start-at-login on or off directly on the plist.
    func setRunsAtLoad(_ on: Bool) throws {
        try syncPlist(keepRunningInBackground: on, launchAtLogin: on)
    }

    /// Extract the running PID from `launchctl print <domain>/<label>`, or nil
    /// if the service is not currently running.
    static func parseRunningPID(from printOutput: String) -> Int32? {
        for rawLine in printOutput.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            if line.hasPrefix("pid = ") {
                let value = line.dropFirst("pid = ".count).trimmingCharacters(in: .whitespaces)
                if let pid = Int32(value), pid > 0 {
                    return pid
                }
            }
        }
        return nil
    }

    /// Start the LaunchAgent if it is not already running.
    @discardableResult
    func ensureRunning(
        runner: LaunchctlRunner = defaultLaunchctlRunner,
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) }
    ) -> String {
        let probe = runner(["print", target])
        if probe.status == 0 {
            if let pid = Self.parseRunningPID(from: probe.output) {
                return "already running pid \(pid)"
            }
            let kick = runner(["kickstart", target])
            if kick.status == 0 {
                return "kickstarted loaded job \(target)"
            }
            return "kickstart failed (\(kick.status)): \(kick.output.trimmingCharacters(in: .whitespacesAndNewlines))"
        }
        guard FileManager.default.fileExists(atPath: file.path) else {
            return "plist missing at \(file.path)"
        }
        var booted = false
        var lastBootstrap = LaunchctlResult(status: -1, output: "")
        for attempt in 0..<4 {
            lastBootstrap = runner(["bootstrap", domain, file.path])
            if lastBootstrap.status == 0 {
                booted = true
                break
            }
            if attempt < 3 {
                sleep(0.3)
            }
        }
        if !booted {
            // Another launcher may have raced to bootstrap it; try kickstart anyway.
            let check = runner(["print", target])
            if check.status != 0 {
                return "bootstrap failed (\(lastBootstrap.status)): \(lastBootstrap.output.trimmingCharacters(in: .whitespacesAndNewlines))"
            }
        }
        let afterBoot = runner(["print", target])
        if afterBoot.status == 0, let pid = Self.parseRunningPID(from: afterBoot.output) {
            return "bootstrapped pid \(pid)"
        }
        let kick = runner(["kickstart", target])
        if kick.status == 0 {
            return "bootstrapped and kickstarted \(target)"
        }
        return "bootstrapped, kickstart failed (\(kick.status)): \(kick.output.trimmingCharacters(in: .whitespacesAndNewlines))"
    }

    /// Stop the LaunchAgent cleanly and wait until the daemon process exits so
    /// scheduled tasks stop immediately and a fast relaunch does not race the
    /// old daemon on the port.
    @discardableResult
    func stopService(
        grace: TimeInterval = 5,
        runner: LaunchctlRunner = defaultLaunchctlRunner,
        isProcessAlive: (Int32) -> Bool = defaultProcessAlive,
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) }
    ) -> String {
        _ = try? syncPlist(keepRunningInBackground: false, launchAtLogin: false)
        let probe = runner(["print", target])
        let pid = probe.status == 0 ? Self.parseRunningPID(from: probe.output) : nil

        var out = runner(["bootout", target])
        if out.status != 0 && FileManager.default.fileExists(atPath: file.path) {
            let fallback = runner(["bootout", domain, file.path])
            if fallback.status == 0 {
                out = fallback
            }
        }

        if let pid {
            let deadline = Date().addingTimeInterval(grace)
            while isProcessAlive(pid) && Date() < deadline {
                sleep(0.05)
            }
            if !isProcessAlive(pid) {
                return "stopped \(target) (pid \(pid) exited)"
            }
            return "bootout \(target) sent (pid \(pid) still exiting after \(Int(grace))s)"
        }
        if probe.status != 0 {
            return "\(target) was already stopped"
        }
        if out.status == 0 {
            return "stopped \(target)"
        }
        return "bootout \(target) exited \(out.status): \(out.output.trimmingCharacters(in: .whitespacesAndNewlines))"
    }
}

/// Read once at launch: whether this shell runs in service mode.
let serviceMode = ServiceMode.load()
