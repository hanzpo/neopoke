import Foundation

/// Any JSON value, for settings and the job profile's free-form parts.
enum JSONValue: Codable, Hashable {
    case string(String), number(Double), bool(Bool), array([JSONValue]), object([String: JSONValue]), null

    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let b = try? c.decode(Bool.self) { self = .bool(b) }
        else if let n = try? c.decode(Double.self) { self = .number(n) }
        else if let s = try? c.decode(String.self) { self = .string(s) }
        else if let a = try? c.decode([JSONValue].self) { self = .array(a) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .string(let s): try c.encode(s)
        case .number(let n): try c.encode(n)
        case .bool(let b): try c.encode(b)
        case .array(let a): try c.encode(a)
        case .object(let o): try c.encode(o)
        case .null: try c.encodeNil()
        }
    }

    var any: Any {
        switch self {
        case .string(let s): s
        case .number(let n): n
        case .bool(let b): b
        case .array(let a): a.map(\.any)
        case .object(let o): o.mapValues(\.any)
        case .null: NSNull()
        }
    }

    var string: String? { if case .string(let s) = self { s } else { nil } }
    var bool: Bool? { if case .bool(let b) = self { b } else { nil } }
    var number: Double? { if case .number(let n) = self { n } else { nil } }
    var strings: [String] { if case .array(let a) = self { a.compactMap(\.string) } else { [] } }

    /// The value as the web's Reset title shows it.
    var shown: String {
        switch self {
        case .array(let a): a.isEmpty ? "none" : a.map(\.shown).joined(separator: ", ")
        case .string(let s): s.isEmpty ? "blank" : s
        case .number(let n): n == n.rounded() ? String(Int(n)) : String(n)
        case .bool(let b): b ? "on" : "off"
        case .object, .null: ""
        }
    }
}

/// One daemon setting, as /api/settings lists it.
struct Setting: Codable, Identifiable, Hashable {
    let key: String
    var value: JSONValue
    let `default`: JSONValue?
    let description: String
    var overridden: Bool
    let label: String?
    let type: String?
    let min: Double?
    let max: Double?
    let choices: [String]?

    var id: String { key }
}

struct Job: Codable, Identifiable, Hashable {
    let id: Int
    var url: String
    var company: String
    var title: String
    var location: String
    var ats: String
    var source: String
    var postedAt: String?
    var foundAt: String
    var stage: String
    var stageAt: String?
    var appliedAt: String?
    var notes: String
    var starred: Bool
    var tab: String
    var fillReport: String
    var fillError: String

    enum CodingKeys: String, CodingKey {
        case id, url, company, title, location, ats, source, stage, notes, starred, tab
        case postedAt = "posted_at", foundAt = "found_at", stageAt = "stage_at", appliedAt = "applied_at"
        case fillReport = "fill_report", fillError = "fill_error"
    }

    var found: String { postedAt ?? foundAt }
    var report: FillReport? { fillReport.isEmpty ? nil : try? JSONDecoder().decode(FillReport.self, from: Data(fillReport.utf8)) }
}

struct FillRow: Codable, Hashable {
    let label: String
    let required: Bool
    let status: String
    let key: String
    let value: String
    let confidence: Double?
    let reason: String
}

struct FillReport: Codable, Hashable {
    let at: String
    let url: String
    let rows: [FillRow]
    let filled: Int
    let check: Int
    let needs: Int

    /// What the filler couldn't settle on its own.
    var attention: [FillRow] {
        rows.filter { $0.status == "uncertain" || $0.status == "failed" || ($0.status == "skip" && $0.required && $0.reason != "already filled") }
    }
}

struct JobMove: Codable, Hashable { let from: String; let to: String; let note: String; let at: String }

struct JobList: Codable {
    let jobs: [Job]
    let stages: [String]
    let moves: [String: [String]]
}

struct JobFile: Codable, Hashable {
    var name: String
    var type: String
    var size: Int?
    var data: String?
}

struct JobProfile: Codable, Hashable {
    struct Answer: Codable, Hashable { var question: String; var answer: String }
    struct Auth: Codable, Hashable { var country: String; var sponsorship: String }
    var profile: [String: String]
    var customAnswers: [Answer]
    var workAuth: [Auth]
    var files: [String: JobFile]
    var settings: [String: JSONValue]
}

struct JobAccount: Codable, Hashable {
    let host: String
    let email: String
    let password: String
}

struct ProfileResponse: Codable {
    let profile: JobProfile
    let accounts: [JobAccount]?
}

struct CycleDay: Codable, Hashable {
    var day: String
    var flow: String
    var symptoms: [String]
    var note: String
}

struct CycleSummary: Codable {
    struct Period: Codable, Hashable { let start: String; let end: String; let days: Int; let length: Int }
    struct Next: Codable, Hashable { let periodStart: String; let periodEnd: String; let ovulation: String; let fertileStart: String; let fertileEnd: String }
    let today: String
    var days: [CycleDay]
    let periods: [Period]
    let cycleDay: Int
    let phase: String
    let avgCycle: Int
    let avgPeriod: Int
    let spread: Int
    let estimated: Bool
    let next: [Next]
    let late: Int
    let symptomChoices: [String]
}

/// A tab in the box's Chrome, and whoever is working in it.
struct BrowserTab: Codable, Identifiable, Hashable {
    struct Holder: Codable, Hashable { let by: String; let label: String? }
    let id: String
    let url: String
    let title: String
    let holder: Holder?

    var mine: Bool { holder?.by == "hanz" }
    var host: String { URL(string: url)?.host() ?? url }
}

/// What a tab's live stream pushes.
struct TabMessage: Decodable {
    let type: String
    let data: String?
    let w: Double?
    let h: Double?
    let url: String?
}

/// A site neo logs itself into and what it knows about it.
struct SiteLogin: Codable, Hashable, Identifiable {
    struct Last: Codable, Hashable { let ok: Bool; let message: String }
    struct Session: Codable, Hashable { let loggedIn: Bool; let at: String; let how: String }
    let site: String
    let hosts: [String]
    let credentialsSite: String
    let credentials: Bool
    let running: String?
    let waitingForCode: Bool
    let pausedUntil: String?
    let last: Last?
    let session: Session?

    var id: String { site }
}

struct LiveLogin: Codable, Hashable {
    struct Step: Codable, Hashable { let at: Double; let text: String }
    let site: String?
    let url: String
    let running: Bool
    let phase: String
    let startedAt: Double
    let finishedAt: Double?
    let error: String?
    let steps: [Step]
    let shotAt: Double?
}

struct Logins: Codable {
    let sites: [SiteLogin]
    let live: LiveLogin?
    let browser: Bool
}

extension API {
    func jobs() async throws -> JobList { try await call("GET", "api/jobs", plain: true) }
    func job(_ id: Int) async throws -> [JobMove] {
        struct R: Decodable { let history: [JobMove] }
        let r: R = try await call("GET", "api/jobs/\(id)", plain: true)
        return r.history
    }
    func addJob(url: String, title: String?) async throws -> (Job, Bool) {
        struct R: Decodable { let job: Job; let new: Bool }
        let r: R = try await call("POST", "api/jobs", ["url": url, "title": title], plain: true)
        return (r.job, r.new)
    }
    func editJob(_ id: Int, _ edit: [String: Any]) async throws -> Job {
        struct R: Decodable { let job: Job }
        let r: R = try await call("POST", "api/jobs/\(id)", edit, plain: true)
        return r.job
    }
    func moveJob(_ id: Int, _ stage: String) async throws -> Job {
        struct R: Decodable { let job: Job }
        let r: R = try await call("POST", "api/jobs/\(id)/stage", ["stage": stage, "note": ""], plain: true)
        return r.job
    }
    func fillJob(_ id: Int) async throws -> Job {
        struct R: Decodable { let job: Job }
        let r: R = try await call("POST", "api/jobs/\(id)/fill", [:], plain: true)
        return r.job
    }
    func jobProfile() async throws -> ProfileResponse { try await call("GET", "api/jobs/profile", plain: true) }
    func saveJobProfile(_ p: JobProfile) async throws -> JobProfile {
        let data = try JSONEncoder().encode(p)
        let body = (try JSONSerialization.jsonObject(with: data) as? [String: Any]) ?? [:]
        let r: ProfileResponse = try await call("POST", "api/jobs/profile", body, plain: true, timeout: 60)
        return r.profile
    }

    func cycle() async throws -> CycleSummary { try await call("GET", "api/cycle") }
    func logCycle(_ d: CycleDay) async throws -> CycleSummary {
        try await call("POST", "api/cycle", ["day": d.day, "flow": d.flow, "symptoms": d.symptoms, "note": d.note])
    }

    func settings() async throws -> [Setting] { try await call("GET", "api/settings", plain: true) }
    func setSetting(_ key: String, _ value: JSONValue) async throws -> JSONValue {
        struct R: Decodable { let value: JSONValue }
        let r: R = try await call("POST", "api/settings", ["key": key, "value": value.any], plain: true)
        return r.value
    }
    func resetSetting(_ key: String) async throws -> JSONValue {
        struct R: Decodable { let value: JSONValue }
        let r: R = try await call("POST", "api/settings/reset", ["key": key], plain: true)
        return r.value
    }
    /// Opens Claude Code's login in a window on `host`; returns the command that attaches to it.
    func openLogin(_ host: String) async throws -> String {
        struct R: Decodable { let attach: String }
        let r: R = try await call("POST", "api/agents/login", ["host": host], timeout: 60)
        return r.attach
    }

    func browserTabs() async throws -> [BrowserTab] { try await call("GET", "api/browser/tabs", plain: true) }
    func openTab(_ url: String) async throws -> BrowserTab { try await call("POST", "api/browser/tabs", ["url": url], plain: true) }
    func closeTab(_ id: String) async throws { let _: Ignored = try await call("POST", "api/browser/tabs/\(Self.escape(id))/close", [:]) }
    func releaseTab(_ id: String) async throws { let _: Ignored = try await call("POST", "api/browser/tabs/\(Self.escape(id))/release", [:]) }
    func tabInput(_ id: String, _ input: [String: Any]) async throws {
        let _: Ignored = try await call("POST", "api/browser/tabs/\(Self.escape(id))/input", input)
    }

    func logins() async throws -> Logins { try await call("GET", "api/logins") }
    func startLogin(_ site: String) async throws { let _: Ignored = try await call("POST", "api/logins/\(Self.escape(site))/login", [:]) }
    func checkLogin(_ site: String) async throws { let _: Ignored = try await call("POST", "api/logins/\(Self.escape(site))/check", [:]) }
    func enterCode(_ code: String) async throws { let _: Ignored = try await call("POST", "api/logins/code", ["code": code]) }
    /// The browser's latest login picture, nil when there is none.
    func loginShot() async throws -> Data? {
        #if DEBUG
        if Demo.on { return Demo.frame("Duo passcode", fields: ["Passcode"]) }
        #endif
        var req = URLRequest(url: URL(string: "api/logins/shot", relativeTo: Config.api)!)
        req.cachePolicy = .reloadIgnoringLocalCacheData
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let data: Data, res: URLResponse
        do { (data, res) = try await URLSession.shared.data(for: req) } catch { throw APIError.unreachable }
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        if code == 404 { return nil }
        guard (200..<300).contains(code) else { throw APIError.server("Error \(code)") }
        return data
    }

    /// A tab's frames and navigations until the task is cancelled.
    func watchTab(_ id: String, _ on: @escaping @MainActor (TabMessage) -> Void) async throws {
        #if DEBUG
        if Demo.on {
            if let m = Demo.tabFrame(id) { await on(m) }
            while true { try await Task.sleep(for: .seconds(3600)) }
        }
        #endif
        var req = URLRequest(url: URL(string: "api/browser/tabs/\(Self.escape(id))/live", relativeTo: Config.api)!)
        req.timeoutInterval = 60
        req.cachePolicy = .reloadIgnoringLocalCacheData
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let (bytes, res) = try await URLSession.shared.bytes(for: req)
        let code = (res as? HTTPURLResponse)?.statusCode ?? 0
        if code == 401 { throw APIError.signedOut }
        guard (200..<300).contains(code) else { throw APIError.server("Error \(code)") }
        for try await line in bytes.lines where line.hasPrefix("data: ") {
            if let m = try? JSONDecoder().decode(TabMessage.self, from: Data(line.dropFirst(6).utf8)) { await on(m) }
        }
    }
}
