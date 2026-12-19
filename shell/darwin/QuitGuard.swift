// Checks whether any scheduled tasks or persistent Bots are actively running
// before quitting the desktop app stops the background daemon.
import Foundation

struct ActiveBackgroundWork: Equatable {
    let runningSchedules: Int
    let workingBots: Int

    var total: Int { runningSchedules + workingBots }
}

enum QuitGuard {
    /// Broker terminal states from internal/app/orchestrator/model/state.go.
    private static let terminalScheduleStates: Set<String> = [
        "success", "failure", "timeout", "cancelled", "spawn_failed",
    ]

    /// Count schedules whose latest run is still in a non-terminal state.
    static func parseRunningSchedules(from data: Data) -> Int {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let rows = obj["schedules"] as? [[String: Any]] else {
            return 0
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

    /// Count active Bots (main chat working or background routine/work running)
    /// from GET /v1/project-assistants.
    static func parseWorkingBots(from data: Data) -> Int {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let rows = obj["bots"] as? [[String: Any]] else {
            return 0
        }
        var active = 0
        for row in rows {
            let mainWorking = (row["status"] as? String) == "working" ? 1 : 0
            let bgWorking = ((row["background_work"] as? [String: Any])?["working"] as? NSNumber)?.intValue ?? 0
            active += mainWorking + max(0, bgWorking)
        }
        return active
    }

    typealias Fetch = (URLRequest, @escaping (Data?, HTTPURLResponse?) -> Void) -> Void

    static func defaultFetch(_ request: URLRequest, completion: @escaping (Data?, HTTPURLResponse?) -> Void) {
        URLSession.shared.dataTask(with: request) { data, response, _ in
            completion(data, response as? HTTPURLResponse)
        }.resume()
    }

    /// Query the local daemon for active schedules and working Bots within a
    /// short timeout so quitting never hangs when the daemon is unavailable.
    static func checkActiveWork(
        base: URL,
        token: String?,
        timeout: TimeInterval = 1.5,
        fetch: @escaping Fetch = defaultFetch,
        completion: @escaping (ActiveBackgroundWork) -> Void
    ) {
        guard let token, !token.isEmpty else {
            completion(ActiveBackgroundWork(runningSchedules: 0, workingBots: 0))
            return
        }

        let group = DispatchGroup()
        let lock = NSLock()
        var schedulesCount = 0
        var botsCount = 0

        func makeRequest(_ path: String) -> URLRequest {
            var request = URLRequest(url: base.appendingPathComponent(path))
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            request.timeoutInterval = timeout
            return request
        }

        group.enter()
        fetch(makeRequest("v1/orchestrator/schedules")) { data, response in
            if response?.statusCode == 200, let data {
                let count = parseRunningSchedules(from: data)
                lock.lock()
                schedulesCount = count
                lock.unlock()
            }
            group.leave()
        }

        group.enter()
        fetch(makeRequest("v1/project-assistants")) { data, response in
            if response?.statusCode == 200, let data {
                let count = parseWorkingBots(from: data)
                lock.lock()
                botsCount = count
                lock.unlock()
            }
            group.leave()
        }

        group.notify(queue: .main) {
            lock.lock()
            let result = ActiveBackgroundWork(runningSchedules: schedulesCount, workingBots: botsCount)
            lock.unlock()
            completion(result)
        }
    }
}
