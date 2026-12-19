// Checks whether any scheduled tasks or persistent Bots are actively running
// before quitting the desktop app stops the background daemon.
import Foundation

struct ActiveBackgroundWork: Equatable {
    let runningSchedules: Int
    let activeBots: Int
    let schedulesKnown: Bool
    let botsKnown: Bool
    let daemonUnreachable: Bool

    var total: Int { runningSchedules + activeBots }
    var isUncertain: Bool { !daemonUnreachable && (!schedulesKnown || !botsKnown) }
}

enum QuitGuard {
    /// Broker terminal states from internal/app/orchestrator/model/state.go,
    /// used only as a fallback when talking to an older daemon that does not
    /// return `active_runs`.
    private static let terminalScheduleStates: Set<String> = [
        "success", "failure", "timeout", "cancelled", "spawn_failed",
    ]

    /// Parse active scheduled runs from GET /v1/orchestrator/schedules.
    /// Prefers the daemon-computed `active_runs` count (which includes
    /// concurrent forced runs and runs whose schedule was deleted) and falls
    /// back to non-terminal `last_run.state` entries for older daemons.
    /// Returns nil when the payload is not a valid schedules response.
    static func parseRunningSchedules(from data: Data) -> Int? {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return nil
        }
        if let activeRuns = obj["active_runs"] as? NSNumber {
            return max(0, activeRuns.intValue)
        }
        guard let rows = obj["schedules"] as? [[String: Any]] else {
            return nil
        }
        var running = 0
        for row in rows {
            guard let lastRun = row["last_run"] as? [String: Any],
                  let state = lastRun["state"] as? String,
                  !state.isEmpty else {
                continue
            }
            if !terminalScheduleStates.contains(state) {
                running += 1
            }
        }
        return running
    }

    /// Parse active Bot turns (running or waiting for permission across main
    /// chats, groups, and background routines) from
    /// GET /v1/project-assistants/status (`ProjectAssistantSourcesResponse`).
    /// Returns nil when the payload is not a valid status response.
    static func parseActiveBotTurns(from data: Data) -> Int? {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              obj["sources"] is [[String: Any]] else {
            return nil
        }
        if let active = obj["active_turns"] as? NSNumber {
            return max(0, active.intValue)
        }
        // Valid ProjectAssistantSourcesResponse omits active_turns when 0
        // (omitempty) or on older daemons.
        return 0
    }

    enum FetchOutcome {
        case http(Int, Data)
        case transportError(Error)
    }

    typealias Fetch = (URLRequest, @escaping (FetchOutcome) -> Void) -> Void

    static func defaultFetch(_ request: URLRequest, completion: @escaping (FetchOutcome) -> Void) {
        URLSession.shared.dataTask(with: request) { data, response, error in
            if let http = response as? HTTPURLResponse {
                completion(.http(http.statusCode, data ?? Data()))
                return
            }
            completion(.transportError(error ?? URLError(.unknown)))
        }.resume()
    }

    /// Query the local daemon for active schedules and active Bot turns under
    /// a hard wall-clock deadline. Always delivers `completion` asynchronously
    /// on the main queue exactly once.
    static func checkActiveWork(
        base: URL,
        token: String?,
        timeout: TimeInterval = 1.5,
        fetch: @escaping Fetch = defaultFetch,
        completion: @escaping (ActiveBackgroundWork) -> Void
    ) {
        guard let token, !token.isEmpty else {
            DispatchQueue.main.async {
                completion(ActiveBackgroundWork(
                    runningSchedules: 0,
                    activeBots: 0,
                    schedulesKnown: false,
                    botsKnown: false,
                    daemonUnreachable: false
                ))
            }
            return
        }

        let lock = NSLock()
        var schedulesCount = 0
        var botsCount = 0
        var schedulesKnown = false
        var botsKnown = false
        var schedulesTransportFailed = false
        var botsTransportFailed = false
        var remaining = 2
        var finished = false

        let timer = DispatchSource.makeTimerSource(queue: .main)

        func finishLocked() {
            guard !finished else { return }
            finished = true
            timer.cancel()
            let unreachable = schedulesTransportFailed && botsTransportFailed
            let result = ActiveBackgroundWork(
                runningSchedules: schedulesCount,
                activeBots: botsCount,
                schedulesKnown: schedulesKnown,
                botsKnown: botsKnown,
                daemonUnreachable: unreachable
            )
            DispatchQueue.main.async {
                completion(result)
            }
        }

        timer.schedule(deadline: .now() + max(0.05, timeout))
        timer.setEventHandler {
            lock.lock()
            finishLocked()
            lock.unlock()
        }
        timer.resume()

        func makeRequest(_ path: String) -> URLRequest {
            var request = URLRequest(url: base.appendingPathComponent(path))
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            request.timeoutInterval = max(0.1, timeout)
            return request
        }

        fetch(makeRequest("v1/orchestrator/schedules")) { outcome in
            lock.lock()
            switch outcome {
            case .http(let status, let data):
                if status == 200, let count = parseRunningSchedules(from: data) {
                    schedulesCount = count
                    schedulesKnown = true
                }
            case .transportError:
                schedulesTransportFailed = true
            }
            remaining -= 1
            if remaining == 0 {
                finishLocked()
            }
            lock.unlock()
        }

        fetch(makeRequest("v1/project-assistants/status")) { outcome in
            lock.lock()
            switch outcome {
            case .http(let status, let data):
                if status == 200, let count = parseActiveBotTurns(from: data) {
                    botsCount = count
                    botsKnown = true
                } else if status == 404 || status == 501 {
                    // Older daemon without project-assistants status route.
                    botsKnown = true
                }
            case .transportError:
                botsTransportFailed = true
            }
            remaining -= 1
            if remaining == 0 {
                finishLocked()
            }
            lock.unlock()
        }
    }
}
