import Foundation

/// The daemon's board API, reached over the tailnet. Same endpoints as hq.hanzpo.com;
/// the app signs in with a paired device token instead of a Google ID token.
enum Config {
    static let api: URL = {
        #if DEBUG
        // Simulator testing: `-apiURL http://localhost:7399` talks to a stub instead.
        if let s = UserDefaults.standard.string(forKey: "apiURL"), let u = URL(string: s) { return u }
        #endif
        return URL(string: "https://neopoke.taila023d5.ts.net")!
    }()
    static let board = URL(string: "https://hq.hanzpo.com")!
}

enum Status: String, Codable, CaseIterable {
    case backlog, queued, running, blocked, awaiting, done, failed, stopped

    var word: String {
        switch self {
        case .backlog: "Backlog"
        case .queued: "Queued"
        case .running: "Working"
        case .blocked: "Needs you"
        case .awaiting: "Awaiting instructions"
        case .done: "Done"
        case .failed: "Failed"
        case .stopped: "Stopped"
        }
    }

    var finished: Bool { self == .done || self == .failed || self == .stopped }
    var live: Bool { self == .queued || self == .running || self == .blocked }
}

struct AgentTask: Codable, Identifiable, Hashable {
    let id: Int
    let goal: String
    let context: String?
    let status: Status
    let kind: String
    let host: String?
    let cwd: String?
    let window: String?
    let progress: String?
    let result: String?
    let error: String?
    let createdAt: String
    let startedAt: String?
    let finishedAt: String?
    let attach: String?
    let hidden: Int
    /// Short title (the agent's own for agent tasks, else from the cheap model); nil until made.
    let title: String?
    /// The pull request the agent opened for a durable task.
    let pr: PullRequest?
    /// The coding agent a durable task runs, e.g. "codex"; nil for quick jobs.
    let agent: String?
    let agentName: String?
    /// GitHub repository ("owner/name") attached to a durable task.
    let repo: String?
    let worktree: String?
    let branch: String?
    let worktreeState: String?
    let mainCheckout: Int?

    var heading: String { title ?? goal }
    var agentLabel: String { agentName ?? "Claude" }

    var durable: Bool { kind == "durable" }
    /// The task's repo short name, or its folder relative to the projects root.
    var folder: String? {
        if let r = repo, !r.isEmpty {
            return r.split(separator: "/").last.map(String.init) ?? r
        }
        guard var c = cwd else { return nil }
        for root in ["/home/ubuntu/projects", "~/projects"] where c.hasPrefix(root) {
            c = String(c.dropFirst(root.count)).trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        }
        return c.isEmpty ? nil : c
    }
    var place: Host { Host.all.first { $0.id == (host ?? "ec2") } ?? Host.all[0] }
    /// What a blocked task is asking, without the "waiting on Hanz:" prefix.
    /// The agent's Claude Code login lapsed and it is waiting to be signed in again.
    var loggedOut: Bool { status == .blocked && (progress ?? "").contains(" is logged out on ") }
    var question: String? { progress.map { $0.replacingOccurrences(of: "waiting on Hanz: ", with: "") } }
}

/// A Claude task's pull request, as GitHub last reported it.
struct PullRequest: Codable, Hashable {
    let url: URL
    let repo: String
    let number: Int
    let title: String?
    /// open, draft, merged or closed; nil until GitHub has answered
    let state: String?
    /// passing, failing or pending; nil when the PR has no checks
    let checks: String?
    let branch: String?

    var merged: Bool { state == "merged" }
    /// Checks only matter while the PR can still merge.
    var liveChecks: String? { state == "merged" || state == "closed" ? nil : checks }
    var words: String {
        let st: String? = switch state {
        case "open": "Open"
        case "draft": "Draft"
        case "merged": "Merged"
        case "closed": "Closed"
        default: nil
        }
        let ch: String? = switch liveChecks {
        case "passing": "Checks passing"
        case "failing": "Checks failing"
        case "pending": "Checks running"
        default: nil
        }
        return [st, ch].compactMap { $0 }.joined(separator: " · ")
    }
}

struct TaskEvent: Codable, Identifiable, Hashable {
    let id: Int
    let ts: String
    let kind: String
    let text: String
}

struct TaskDetail: Codable {
    let events: [TaskEvent]
}

struct TranscriptEntry: Codable, Hashable {
    let ts: String?
    let role: String
    let kind: String
    let text: String
    /// the model behind an agent's reply, e.g. "claude-opus-5-5"
    let model: String?
    /// ids of pictures sent with a message; fetch each with `API.media`
    let images: [String]?
}

/// "claude-opus-5-5" or "claude-sonnet-4-5-20250929" as "Opus 5.5" / "Sonnet 4.5".
func prettyModel(_ id: String) -> String {
    guard id.hasPrefix("claude-") else { return String(id.split(separator: "/").last ?? Substring(id)) }
    let parts = id.split(separator: "-").map(String.init).filter { $0 != "claude" && !($0.count == 8 && Int($0) != nil) }
    guard let family = parts.first(where: { Int($0) == nil }) else { return id }
    let version = parts.filter { Int($0) != nil }.joined(separator: ".")
    return version.isEmpty ? family.capitalized : "\(family.capitalized) \(version)"
}

struct ChatTurn: Codable, Identifiable, Hashable {
    let id: Int
    let role: String
    let text: String
    let ts: String
    /// ids of pictures sent with the turn; fetch each with `API.media`
    let images: [String]?
}

struct ChatState: Codable {
    let room: String?
    let busy: Bool
    let turns: [ChatTurn]
}

/// A coding agent a durable task can run.
struct AgentKind: Codable, Identifiable, Hashable {
    let id: String
    let name: String
    let `default`: Bool
}

/// One entry per agent that has reported its limits, plus OpenCode Go.
struct Usage: Decodable {
    struct Window: Decodable {
        let usedPercentage: Double
        let resetsAt: Double?
        let windowMinutes: Double?

        var label: String {
            let m = Int((windowMinutes ?? 0).rounded())
            switch m {
            case ..<1: return "Window"
            case 1440: return "Day"
            case 10080: return "Week"
            case 43200: return "Month"
            case let m where m % 1440 == 0: return "\(m / 1440) days"
            case let m where m >= 60: return "\(Int((Double(m) / 60).rounded())) hours"
            default: return "\(m) minutes"
            }
        }
    }
    struct Agent { let id: String; let windows: [Window]; let at: String? }
    struct GoWindow: Codable { let percent: Double; let resetsAt: String? }
    struct Go: Codable { let rolling: GoWindow?; let weekly: GoWindow?; let monthly: GoWindow? }
    let agents: [Agent]
    let go: Go?

    private struct Key: CodingKey {
        let stringValue: String
        init(stringValue: String) { self.stringValue = stringValue }
        var intValue: Int? { nil }
        init?(intValue: Int) { nil }
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: Key.self)
        go = try? c.decodeIfPresent(Go.self, forKey: Key(stringValue: "go"))
        agents = c.allKeys.filter { $0.stringValue != "go" }.compactMap { key in
            guard let a = try? c.nestedContainer(keyedBy: Key.self, forKey: key) else { return nil }
            let windows = a.allKeys.compactMap { try? a.decode(Window.self, forKey: $0) }
                .sorted { ($0.windowMinutes ?? .greatestFiniteMagnitude) < ($1.windowMinutes ?? .greatestFiniteMagnitude) }
            return Agent(id: key.stringValue, windows: windows, at: try? a.decode(String.self, forKey: Key(stringValue: "at")))
        }
    }
}

/// A conversation the Chat tab lists: main neo, or a room a recipe posts into.
struct Channel: Codable, Identifiable, Hashable {
    struct Last: Codable, Hashable { let role: String; let text: String; let ts: String }
    let id: String
    let name: String
    let kind: String
    let muted: Bool
    let busy: Bool
    let last: Last?

    var ref: ChannelRef { ChannelRef(id: id, name: name, kind: kind) }
}

/// What a channel conversation needs to open; stable while the list's previews change.
struct ChannelRef: Hashable {
    let id: String
    let name: String
    let kind: String

    var main: Bool { kind == "main" }
}

struct Message: Codable { let message: String }

struct Ignored: Decodable {}

/// The task a todo's agent:: field points at.
struct LinkedTask: Codable, Hashable {
    let id: Int
    let status: Status
    let kind: String?
    let title: String?
    let progress: String?
}

/// One line of to do.md.
struct Todo: Codable, Hashable {
    let path: String
    let line: Int
    let id: String?
    var text: String
    var done: Bool
    var fields: [String: String]?
    var heading: [String]?
    let indent: Int?
    var task: LinkedTask?

    var key: String { "\(path):\(line)" }
    var target: String { id.map { "^\($0)" } ?? String(line) }
    var section: String { heading?.last ?? "" }
    var due: String? { fields?["due"].flatMap { $0.isEmpty ? nil : $0 } }
}

struct Todos: Codable {
    let path: String
    let version: String
    var items: [Todo]
    var headings: [String]
}

struct Today: Codable {
    struct Deadline: Codable, Hashable { let course: String?; let kind: String?; let title: String; let due: String; let url: String? }
    struct Event: Codable, Hashable { let id: String; let summary: String; let start: String; let end: String; let allDay: Bool?; let location: String?; let link: String? }
    struct Mail: Codable, Hashable { let id: String; let from: String; let subject: String; let snippet: String?; let received: String? }
    let deadlines: [Deadline]
    let events: [Event]
    let eventsError: String?
    var inbox: [Mail]
    var todos: [Todo]
    let waiting: [AgentTask]
    let name: String?
    /// Gmail granted the modify permission, so mail can be archived, not only removed from Home
    let canArchive: Bool?
}

/// A note in Hanz's vault.
struct Note: Codable, Hashable {
    let path: String
    let title: String
    let mtime: Double?
    let size: Int?
}

struct NoteFile: Codable {
    let path: String
    let text: String
    /// a hash of the text as read; saves send it back so the daemon can merge
    let version: String
    let mtime: Double?
}

struct SavedNote: Decodable {
    let path: String
    let text: String
    let version: String
    /// the note changed elsewhere since it was read, and the two were merged
    let merged: Bool
}

struct Hit: Codable, Hashable {
    let path: String
    /// 0 when the note's name matched
    let line: Int
    let text: String

    var name: String { String(path.split(separator: "/").last ?? Substring(path)).replacingOccurrences(of: ".md", with: "") }
}

/// What /api/stream pushes.
struct Pushed: Decodable {
    let type: String
    let tasks: [AgentTask]?
    let id: Int?
    let line: String?
    let version: String?
}

enum APIError: LocalizedError {
    case signedOut, unreachable, server(String), stale(String)
    var errorDescription: String? {
        switch self {
        case .signedOut: "Signed out"
        case .unreachable: "Can't reach neo. Is Tailscale on?"
        case .server(let m), .stale(let m): m
        }
    }
}

struct API {
    let token: String

    private static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return d
    }()

    private static let plainDecoder = JSONDecoder()

    static func isCancellation(_ error: Error) -> Bool {
        if error is CancellationError { return true }
        if let u = error as? URLError, u.code == .cancelled { return true }
        return false
    }

    /// `plain` keeps snake_case keys as they are, for replies with free-form dictionaries.
    func call<T: Decodable>(_ method: String, _ path: String, _ body: [String: Any?]? = nil, plain: Bool = false, timeout: TimeInterval = 20) async throws -> T {
        let decoder = plain ? Self.plainDecoder : Self.decoder
        #if DEBUG
        if Demo.on {
            let data = Demo.response(method, path, body?.compactMapValues { $0 } ?? [:])
            if let e = (try? JSONSerialization.jsonObject(with: data) as? [String: Any])?["error"] as? String { throw APIError.server(e) }
            return try decoder.decode(T.self, from: data)
        }
        #endif
        var req = URLRequest(url: URL(string: path, relativeTo: Config.api)!)
        req.httpMethod = method
        req.timeoutInterval = timeout
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body.compactMapValues { $0 })
        }
        let data: Data, res: URLResponse
        do {
            (data, res) = try await URLSession.shared.data(for: req)
        } catch {
            if Self.isCancellation(error) { throw error }
            throw APIError.unreachable
        }
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else {
            let msg = (try? JSONSerialization.jsonObject(with: data) as? [String: Any])?["error"] as? String
            if code == 409 { throw APIError.stale(msg ?? "Error 409") }
            throw APIError.server(msg ?? "Error \(code)")
        }
        return try decoder.decode(T.self, from: data)
    }

    func tasks() async throws -> [AgentTask] { try await call("GET", "api/tasks") }
    func detail(_ id: Int) async throws -> TaskDetail { try await call("GET", "api/tasks/\(id)") }
    func transcript(_ id: Int) async throws -> [TranscriptEntry] { try await call("GET", "api/tasks/\(id)/transcript") }
    func screen(_ id: Int, pane: Int) async throws -> String {
        struct S: Codable { let screen: String }
        let s: S = try await call("GET", "api/tasks/\(id)/screen?pane=\(pane)")
        return s.screen
    }
    func usage() async throws -> Usage { try await call("GET", "api/usage") }
    func agents() async throws -> [AgentKind] { try await call("GET", "api/agents") }
    func registerPush(_ token: String, sandbox: Bool) async throws {
        let _: [String: Bool] = try await call("POST", "api/devices/push", ["token": token, "sandbox": sandbox])
    }
    func channels() async throws -> [Channel] { try await call("GET", "api/channels") }
    func chat(room: String) async throws -> ChatState { try await call("GET", "api/chat?room=\(Self.escape(room))") }
    /// `images` are JPEG, PNG, GIF or WebP bytes, at most four.
    func say(_ text: String, room: String, images: [Data] = []) async throws {
        let pictures: [String]? = images.isEmpty ? nil : images.map { $0.base64EncodedString() }
        let _: [String: Bool] = try await call("POST", "api/chat", ["text": text, "room": room, "images": pictures], timeout: images.isEmpty ? 20 : 120)
    }
    /// A stored chat picture's bytes.
    func media(_ id: String) async throws -> Data {
        #if DEBUG
        if Demo.on { throw APIError.unreachable }
        #endif
        var req = URLRequest(url: URL(string: "api/chat/media/\(Self.escape(id))", relativeTo: Config.api)!)
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let data: Data, res: URLResponse
        do {
            (data, res) = try await URLSession.shared.data(for: req)
        } catch {
            if Self.isCancellation(error) { throw error }
            throw APIError.unreachable
        }
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else { throw APIError.server("Error \(code)") }
        return data
    }
    func mute(_ room: String, _ muted: Bool) async throws {
        let _: [String: Bool] = try await call("POST", "api/channels/\(Self.escape(room))/mute", ["muted": muted])
    }

    /// Matrix room ids ("!abc:hanzpo.com") as one path segment or query value.
    static func escape(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? s
    }

    func create(goal: String, kind: String?, host: String, cwd: String?, agent: String?, repo: String? = nil, backlog: Bool = false, mainCheckout: Bool = false) async throws -> AgentTask {
        var body: [String: Any?] = ["goal": goal, "kind": kind, "host": host, "cwd": cwd, "agent": agent, "repo": repo]
        if backlog { body["backlog"] = true }
        if mainCheckout { body["main_checkout"] = true }
        return try await call("POST", "api/tasks", body)
    }
    func startTask(_ id: Int) async throws -> AgentTask { try await call("POST", "api/tasks/\(id)/start", [:]) }
    func editTask(_ id: Int, goal: String) async throws -> AgentTask { try await call("POST", "api/tasks/\(id)/edit", ["goal": goal]) }
    func deleteTask(_ id: Int) async throws { let _: [String: Bool] = try await call("POST", "api/tasks/\(id)/delete", [:]) }
    func removeWorktree(_ id: Int) async throws -> String { try await (call("POST", "api/tasks/\(id)/remove-worktree", [:]) as Message).message }
    /// `images` are JPEG, PNG, GIF or WebP bytes, at most four.
    func message(_ id: Int, _ text: String, images: [Data] = []) async throws -> String {
        let pictures: [String]? = images.isEmpty ? nil : images.map { $0.base64EncodedString() }
        return try await (call("POST", "api/tasks/\(id)/message", ["text": text, "images": pictures], timeout: images.isEmpty ? 20 : 120) as Message).message
    }
    func shell(_ id: Int, _ command: String) async throws -> String { try await (call("POST", "api/tasks/\(id)/shell", ["command": command]) as Message).message }
    /// Key names (enter, escape, ctrl+c, up) and literal text typed without an Enter, in order.
    func keys(_ id: Int, pane: Int, _ keys: [String]) async throws -> String {
        try await (call("POST", "api/tasks/\(id)/keys", ["pane": pane, "keys": keys]) as Message).message
    }
    func dev(_ id: Int, _ command: String?) async throws -> String { try await (call("POST", "api/tasks/\(id)/dev", ["command": command]) as Message).message }
    func stop(_ id: Int) async throws -> String { try await (call("POST", "api/tasks/\(id)/stop", [:]) as Message).message }
    func close(_ id: Int) async throws -> String { try await (call("POST", "api/tasks/\(id)/close", [:]) as Message).message }
    func hide(_ id: Int, _ hidden: Bool) async throws { let _: [String: Bool] = try await call("POST", "api/tasks/\(id)/hide", ["hidden": hidden]) }
    func hideFinished(kind: String?) async throws { let _: [String: Int] = try await call("POST", "api/tasks/hide-finished", ["kind": kind]) }

    func today() async throws -> Today { try await call("GET", "api/today") }
    func todos() async throws -> Todos { try await call("GET", "api/todos") }
    func addTodo(_ text: String, under: String?, fields: [String: String]? = nil) async throws {
        let _: Ignored = try await call("POST", "api/todos", ["text": text, "under": under, "fields": fields])
    }
    /// `edit` takes the board's keys: tick, untick, text, fields, move_under, delete.
    func editTodo(_ target: String, _ edit: [String: Any]) async throws {
        var body: [String: Any?] = edit
        body["target"] = target
        let _: Ignored = try await call("POST", "api/todos/edit", body)
    }
    /// `target` and `before` are "^id" or a line number; a line number needs the `version` it was read at.
    func moveTodo(_ target: String, list: String?, before: String?, version: String?) async throws {
        let _: Ignored = try await call("POST", "api/todos/move", ["target": target, "list": list, "before": before, "version": version])
    }
    /// op is add, rename, delete or move; returns the lists after it.
    func lists(_ op: String, name: String, to: String? = nil, before: String? = nil) async throws -> [String] {
        struct R: Decodable { let headings: [String] }
        let r: R = try await call("POST", "api/todos/lists", ["op": op, "name": name, "to": to, "before": before])
        return r.headings
    }
    /// Drops a mail from Today; true when Gmail archived it too.
    func archiveMail(_ id: String) async throws -> Bool {
        struct R: Decodable { let archived: Bool }
        let r: R = try await call("POST", "api/inbox/archive", ["id": id])
        return r.archived
    }
    func runTodo(_ target: String) async throws { let _: Ignored = try await call("POST", "api/todos/run", ["target": target], timeout: 60) }

    func notes() async throws -> [Note] { try await call("GET", "api/notes") }
    func note(_ path: String) async throws -> NoteFile { try await call("GET", "api/notes/file?path=\(Self.escape(path))") }
    /// version "" creates the note
    func saveNote(_ path: String, base: String, version: String, text: String) async throws -> SavedNote {
        try await call("POST", "api/notes/file", ["path": path, "base": base, "version": version, "text": text])
    }
    func searchNotes(_ q: String) async throws -> [Hit] { try await call("GET", "api/notes/search?q=\(Self.escape(q))") }
    func backlinks(_ path: String) async throws -> [Hit] { try await call("GET", "api/notes/backlinks?path=\(Self.escape(path))") }
    func moveNote(_ from: String, to: String) async throws { let _: Ignored = try await call("POST", "api/notes/move", ["from": from, "to": to]) }
    func deleteNote(_ path: String) async throws { let _: Ignored = try await call("POST", "api/notes/delete", ["path": path]) }

    /// Reads /api/stream until it ends or the task is cancelled, handing each pushed change to `on`.
    func stream(_ on: @escaping @MainActor (Pushed) -> Void) async throws {
        #if DEBUG
        if Demo.on {
            for (delay, frame) in Demo.stream {
                try await Task.sleep(for: .seconds(delay))
                if let p = try? Self.decoder.decode(Pushed.self, from: frame) { await on(p) }
            }
            while true { try await Task.sleep(for: .seconds(3600)) }
        }
        #endif
        var req = URLRequest(url: URL(string: "api/stream", relativeTo: Config.api)!)
        req.timeoutInterval = 60
        req.cachePolicy = .reloadIgnoringLocalCacheData
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let (bytes, res) = try await URLSession.shared.bytes(for: req)
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else { throw APIError.server("Error \(code)") }
        for try await line in bytes.lines where line.hasPrefix("data: ") {
            if let p = try? Self.decoder.decode(Pushed.self, from: Data(line.dropFirst(6).utf8)) { await on(p) }
        }
    }
}

/// Built once: every list row reads a date or two, and a formatter is slow to make.
private enum ISO {
    static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    static let plain = ISO8601DateFormatter()
}

extension String {
    /// SQLite timestamps ("2026-10-06T03:32:50.123Z") as dates.
    var date: Date? { ISO.fractional.date(from: self) ?? ISO.plain.date(from: self) }

    var ago: String {
        guard let d = date else { return "" }
        let s = max(0, Date().timeIntervalSince(d))
        if s < 45 { return "Just now" }
        if s < 3600 { return "\(Int((s / 60).rounded()))m ago" }
        if s < 86400 { return "\(Int((s / 3600).rounded()))h ago" }
        return "\(Int((s / 86400).rounded()))d ago"
    }
}

/// Where a durable task runs.
struct Host: Identifiable {
    let id: String
    let name: String
    let icon: String
    let root: String

    static let all = [
        Host(id: "ec2", name: "EC2", icon: "server.rack", root: "/home/ubuntu/projects/…"),
        Host(id: "mac", name: "Mac", icon: "laptopcomputer", root: "~/projects/…"),
    ]
}
