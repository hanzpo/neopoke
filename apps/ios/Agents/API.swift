import Foundation

/// The daemon's board API, reached over the tailnet. Same endpoints as agents.hanzpo.com;
/// the app signs in with a paired device token instead of a Google ID token.
enum Config {
    static let api: URL = {
        #if DEBUG
        // Simulator testing: `-apiURL http://localhost:7399` talks to a stub instead.
        if let s = UserDefaults.standard.string(forKey: "apiURL"), let u = URL(string: s) { return u }
        #endif
        return URL(string: "https://neopoke.taila023d5.ts.net")!
    }()
    static let board = URL(string: "https://agents.hanzpo.com")!
}

enum Status: String, Codable, CaseIterable {
    case queued, running, blocked, awaiting, done, failed, stopped

    var word: String {
        switch self {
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

    var heading: String { title ?? goal }
    var agentLabel: String { agentName ?? "Claude" }

    var durable: Bool { kind == "durable" }
    /// The task's folder relative to the projects root; nil when it is the root itself.
    var folder: String? {
        guard var c = cwd else { return nil }
        for root in ["/home/ubuntu/projects", "~/projects"] where c.hasPrefix(root) {
            c = String(c.dropFirst(root.count)).trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        }
        return c.isEmpty ? nil : c
    }
    var place: Host { Host.all.first { $0.id == (host ?? "ec2") } ?? Host.all[0] }
    /// What a blocked task is asking, without the "waiting on Hanz:" prefix.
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
        let resetsAt: Double
        let windowMinutes: Int

        var label: String {
            switch windowMinutes {
            case 1440: "Day"
            case 10080: "Week"
            case 43200: "Month"
            case let m where m % 1440 == 0: "\(m / 1440) days"
            case let m where m >= 60: "\(Int((Double(m) / 60).rounded())) hours"
            case let m: "\(m) minutes"
            }
        }
    }
    struct Agent { let id: String; let windows: [Window]; let at: String? }
    struct GoWindow: Codable { let percent: Double; let resetsAt: String }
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
            let windows = a.allKeys.compactMap { try? a.decode(Window.self, forKey: $0) }.sorted { $0.windowMinutes < $1.windowMinutes }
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

enum APIError: LocalizedError {
    case signedOut, unreachable, server(String)
    var errorDescription: String? {
        switch self {
        case .signedOut: "Signed out"
        case .unreachable: "Can't reach neo. Is Tailscale on?"
        case .server(let m): m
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

    private func call<T: Decodable>(_ method: String, _ path: String, _ body: [String: Any?]? = nil, timeout: TimeInterval = 20) async throws -> T {
        #if DEBUG
        if Demo.on { return try Self.decoder.decode(T.self, from: Demo.response(method, path)) }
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
        do { (data, res) = try await URLSession.shared.data(for: req) } catch { throw APIError.unreachable }
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else {
            let msg = (try? JSONSerialization.jsonObject(with: data) as? [String: Any])?["error"] as? String
            throw APIError.server(msg ?? "Error \(code)")
        }
        return try Self.decoder.decode(T.self, from: data)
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
        do { (data, res) = try await URLSession.shared.data(for: req) } catch { throw APIError.unreachable }
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else { throw APIError.server("Error \(code)") }
        return data
    }
    func mute(_ room: String, _ muted: Bool) async throws {
        let _: [String: Bool] = try await call("POST", "api/channels/\(Self.escape(room))/mute", ["muted": muted])
    }

    /// Matrix room ids ("!abc:hanzpo.com") as one path segment or query value.
    private static func escape(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? s
    }

    func create(goal: String, kind: String?, host: String, cwd: String?, agent: String?) async throws -> AgentTask {
        try await call("POST", "api/tasks", ["goal": goal, "kind": kind, "host": host, "cwd": cwd, "agent": agent])
    }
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
    func hideFinished(kind: String) async throws { let _: [String: Int] = try await call("POST", "api/tasks/hide-finished", ["kind": kind]) }
}

extension String {
    /// SQLite timestamps ("2026-10-06T03:32:50.123Z") as dates.
    var date: Date? {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.date(from: self) ?? ISO8601DateFormatter().date(from: self)
    }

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
        Host(id: "cloud", name: "Cloud", icon: "cloud", root: "/home/cloud/projects/…"),
        Host(id: "mac", name: "Mac", icon: "laptopcomputer", root: "~/projects/…"),
    ]
}
