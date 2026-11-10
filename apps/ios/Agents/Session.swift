import AuthenticationServices
import Foundation
import Observation
import Security
import SwiftUI
import UIKit

/// The device token lives in the Keychain. Signing in opens the board's pairing page in a
/// Safari sheet: Hanz signs in with Google there, the daemon mints a token for this device,
/// and the page hands it back through agents://auth.
enum Keychain {
    private static let service = "com.hanzpo.agents"
    private static let account = "device-token"

    static func read() -> String? {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: account, kSecReturnData as String: true]
        var out: AnyObject?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let data = out as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    static func write(_ token: String?) {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: account]
        SecItemDelete(q as CFDictionary)
        guard let token else { return }
        var add = q
        add[kSecValueData as String] = Data(token.utf8)
        add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
        SecItemAdd(add as CFDictionary, nil)
    }
}

final class AuthPresenter: NSObject, ASWebAuthenticationPresentationContextProviding {
    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.first ?? ASPresentationAnchor()
    }
}

@MainActor @Observable
final class AppModel {
    var token: String? = {
        #if DEBUG
        // Simulator testing: `-demo YES` shows sample data with no daemon.
        if Demo.on { return "dev_demo" }
        // Simulator testing: `simctl launch ... -deviceToken dev_...` skips the Safari sign-in.
        if let t = UserDefaults.standard.string(forKey: "deviceToken"), t.hasPrefix("dev_") { return t }
        #endif
        return Keychain.read()
    }()
    /// The last tasks fetched, kept on the phone so a launch shows the board at once
    /// instead of an empty list that fills in a moment later.
    var tasks: [AgentTask] = LastSeen.load("tasks") ?? []
    var usage: Usage?
    /// The coding agents durable tasks can run, from the daemon.
    var agents: [AgentKind] = []
    var error: String?
    var loaded = LastSeen.load("tasks", as: [AgentTask].self) != nil
    /// the selected tab; a notification tap can switch it
    var tab: String = {
        #if DEBUG
        // Simulator testing: `-tab chat` opens on that tab.
        if let t = UserDefaults.standard.string(forKey: "tab") { return ["board": "agents", "quick": "agents"][t] ?? t }
        if UserDefaults.standard.string(forKey: "note") != nil { return "notes" }
        #endif
        return "today"
    }()
    /// Board or List on the Agents tab
    var agentsMode: String = {
        #if DEBUG
        // Simulator testing: `-view list` opens the Agents tab on its list.
        if UserDefaults.standard.string(forKey: "view") == "list" { return "List" }
        #endif
        return "Board"
    }()
    /// bumped when the Chat tab is tapped while already showing, to jump to the newest message
    var chatReselect = 0
    /// a channel (room id) to open in the Chat tab, from a tapped notification
    var openChannel: String?
    /// a channel kind to open on launch: `-channel swejobs` (DEBUG, simulator testing)
    var openChannelKind: String? = {
        #if DEBUG
        return UserDefaults.standard.string(forKey: "channel")
        #else
        return nil
        #endif
    }()
    /// the channel conversation on screen, so its own pushes don't banner over it
    var channelOnScreen: String?
    /// a task to open on the board, from a tapped notification
    var openTask: Int? = {
        #if DEBUG
        // Simulator testing: `-task 12` opens that task.
        let t = UserDefaults.standard.integer(forKey: "task")
        if t > 0 { return t }
        #endif
        return nil
    }()
    var boardPath: [Int] = []
    var todayPath: [Int] = []
    var tasksPath: [Int] = []
    var notesPath: [String] = {
        #if DEBUG
        // Simulator testing: `-note "areas/school/cs 241.md"` opens that note.
        if let n = UserDefaults.standard.string(forKey: "note") { return [n] }
        #endif
        return []
    }()
    var chatPath: [ChannelRef] = []
    /// whether the selected tab has a task, note or conversation open, which hides the tab bar
    var pushed: Bool {
        switch tab {
        case "agents": !boardPath.isEmpty
        case "today": !todayPath.isEmpty
        case "tasks": !tasksPath.isEmpty
        case "notes": !notesPath.isEmpty
        default: !chatPath.isEmpty
        }
    }

    /// to do.md, shared by Today and Tasks
    var todos: Todos? = LastSeen.load("todos")
    var today: Today? = LastSeen.load("today")
    var todoError: String?
    /// the daemon is pushing changes, so polls slow down
    var connected = false
    /// each running agent's latest line of output, from the stream
    var lines: [Int: String] = [:]
    /// bumps when to do.md changes
    var todosEpoch = 0
    /// bumps when any note changes
    var notesEpoch = 0
    var lastRefresh = Date.distantPast
    private var streamRetry = 0
    private let presenter = AuthPresenter()
    private var authSession: ASWebAuthenticationSession?

    var api: API? { token.map(API.init) }

    func signIn() {
        var url = URLComponents(url: Config.board, resolvingAgainstBaseURL: false)!
        url.queryItems = [URLQueryItem(name: "pair", value: UIDevice.current.name)]
        let session = ASWebAuthenticationSession(url: url.url!, callback: .customScheme("agents")) { [weak self] callback, err in
            Task { @MainActor in
                guard let self else { return }
                if let callback, let token = URLComponents(url: callback, resolvingAgainstBaseURL: false)?
                    .queryItems?.first(where: { $0.name == "token" })?.value, token.hasPrefix("dev_") {
                    Keychain.write(token)
                    self.token = token
                    self.error = nil
                    await self.refresh()
                } else if let err, (err as? ASWebAuthenticationSessionError)?.code != .canceledLogin {
                    self.error = err.localizedDescription
                }
            }
        }
        session.presentationContextProvider = presenter
        session.prefersEphemeralWebBrowserSession = false
        authSession = session
        session.start()
    }

    func signOut() {
        Keychain.write(nil)
        token = nil
        tasks = []
        todos = nil
        today = nil
        usage = nil
        agents = []
        loaded = false
        LastSeen.clear()
    }

    func refresh() async {
        guard let api else { return }
        lastRefresh = Date()
        do {
            let fetched = try await api.tasks()
            // The first fetch replaces what was cached in place; only later changes animate.
            var t = Transaction()
            t.disablesAnimations = !loaded
            withTransaction(t) { tasks = fetched }
            LastSeen.save(fetched, "tasks")
            error = nil
            loaded = true
        } catch APIError.signedOut {
            signOut()
        } catch {
            self.error = error.localizedDescription
        }
        usage = try? await api.usage()
    }

    func loadAgents() async {
        guard agents.isEmpty, let api, let a = try? await api.agents() else { return }
        agents = a
    }

    func agentName(_ id: String) -> String {
        agents.first { $0.id == id }?.name ?? ["claude": "Claude", "codex": "Codex", "opencode": "OpenCode"][id] ?? id.capitalized
    }

    /// Run `body` and refresh; returns the error text, if any, for a toast.
    func run(_ body: (API) async throws -> Void) async -> String? {
        guard let api else { return "Signed out" }
        do {
            try await body(api)
            await refresh()
            return nil
        } catch {
            return error.localizedDescription
        }
    }

    var durable: [AgentTask] { tasks.filter { $0.durable && $0.hidden == 0 } }
    var visible: [AgentTask] { tasks.filter { $0.hidden == 0 } }
    var blockedCount: Int { tasks.filter { $0.status == .blocked }.count }

    /// Polls every 3s, or every 30s while the stream is up.
    func poll() async {
        while !Task.isCancelled {
            if !connected || Date().timeIntervalSince(lastRefresh) >= 30 { await refresh() }
            try? await Task.sleep(for: .seconds(3))
        }
    }

    /// Keeps /api/stream open, reconnecting with backoff, until cancelled.
    func live() async {
        while !Task.isCancelled, let api {
            do {
                try await api.stream { [weak self] p in self?.apply(p) }
            } catch APIError.signedOut {
                signOut()
                return
            } catch {}
            connected = false
            if Task.isCancelled { return }
            let wait = min(30, pow(2, Double(streamRetry)))
            streamRetry += 1
            try? await Task.sleep(for: .seconds(wait))
        }
        connected = false
    }

    private func apply(_ p: Pushed) {
        streamRetry = 0
        connected = true
        switch p.type {
        case "hello":
            Task { await refresh() }
            todosEpoch += 1
        case "tasks":
            var byId = Dictionary(tasks.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            for t in p.tasks ?? [] { byId[t.id] = t }
            tasks = byId.values.sorted { $0.id > $1.id }
        case "line":
            if let id = p.id, let l = p.line { lines[id] = l }
        case "todos":
            todosEpoch += 1
        case "notes":
            notesEpoch += 1
        default:
            break
        }
    }

    func loadTodos() async {
        guard let api else { return }
        do {
            let t = try await api.todos()
            todos = t
            LastSeen.save(t, "todos")
            todoError = nil
        } catch {
            todoError = error.localizedDescription
        }
    }

    func loadToday() async {
        guard let api else { return }
        do {
            let t = try await api.today()
            today = t
            LastSeen.save(t, "today")
            todoError = nil
        } catch {
            todoError = error.localizedDescription
        }
        if todos == nil { await loadTodos() }
    }

    private func patch(_ t: Todo, _ change: (inout Todo) -> Void) {
        if let i = todos?.items.firstIndex(where: { $0.key == t.key }) { change(&todos!.items[i]) }
        if let i = today?.todos.firstIndex(where: { $0.key == t.key }) { change(&today!.todos[i]) }
    }

    func editTodo(_ t: Todo, _ edit: [String: Any], optimistic: ((inout Todo) -> Void)? = nil) {
        if let optimistic { withAnimation(.smooth(duration: 0.25)) { patch(t, optimistic) } }
        Task {
            do { try await api?.editTodo(t.target, edit) } catch { todoError = error.localizedDescription }
            await reloadTodos()
        }
    }

    func runTodo(_ t: Todo) {
        patch(t) { $0.task = LinkedTask(id: 0, status: .queued, kind: nil, title: nil, progress: nil) }
        Task {
            do { try await api?.runTodo(t.target) } catch { todoError = error.localizedDescription }
            await reloadTodos()
            await refresh()
        }
    }

    func addTodo(_ text: String, under: String) {
        let text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        Task {
            do { try await api?.addTodo(text, under: under.isEmpty ? nil : under) } catch { todoError = error.localizedDescription }
            await reloadTodos()
        }
    }

    func reloadTodos() async {
        await loadTodos()
        if today != nil { await loadToday() }
    }
}

/// What the app last showed, kept in UserDefaults so the next launch opens on it while
/// fresh data loads. Cleared on sign-out.
enum LastSeen {
    private static let prefix = "lastSeen."

    static func load<T: Decodable>(_ key: String, as type: T.Type = T.self) -> T? {
        guard let data = UserDefaults.standard.data(forKey: prefix + key) else { return nil }
        return try? JSONDecoder().decode(T.self, from: data)
    }

    static func save<T: Encodable>(_ value: T, _ key: String) {
        if let data = try? JSONEncoder().encode(value) { UserDefaults.standard.set(data, forKey: prefix + key) }
    }

    static func clear() {
        for key in UserDefaults.standard.dictionaryRepresentation().keys where key.hasPrefix(prefix) {
            UserDefaults.standard.removeObject(forKey: key)
        }
    }
}
