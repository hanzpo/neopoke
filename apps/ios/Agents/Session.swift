import AuthenticationServices
import Foundation
import Observation
import Security
import SwiftUI
import UIKit

/// Routes pushed inside the Projects tab's NavigationStack.
enum ProjectRoute: Hashable {
    case repo(String)
    case task(Int)
}

/// Explicit authentication state machine for device-token pairing.
enum AuthState: Equatable {
    case signedOut(error: String?)
    case signingIn
    case signedIn(token: String)
}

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
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        if let window = scenes.compactMap(\.keyWindow).first ?? scenes.first?.windows.first {
            return window
        }
        return UIWindow(windowScene: scenes[0])
    }
}

@MainActor @Observable
final class AppModel {
    var authState: AuthState = {
        #if DEBUG
        // Simulator testing: `-demo YES` shows sample data with no daemon.
        if Demo.on { return .signedIn(token: "dev_demo") }
        // Simulator testing: `simctl launch ... -deviceToken dev_...` skips the Safari sign-in.
        if let t = UserDefaults.standard.string(forKey: "deviceToken"), t.hasPrefix("dev_") { return .signedIn(token: t) }
        #endif
        if let t = Keychain.read() { return .signedIn(token: t) }
        return .signedOut(error: nil)
    }()

    var token: String? {
        if case .signedIn(let t) = authState { return t }
        return nil
    }

    var isSigningIn: Bool {
        if case .signingIn = authState { return true }
        return false
    }

    var authError: String? {
        if case .signedOut(let e) = authState { return e }
        return nil
    }

    /// The last tasks fetched, kept on the phone so a launch shows the board at once
    /// instead of an empty list that fills in a moment later.
    var tasks: [AgentTask] = LastSeen.load("tasks") ?? []
    var usage: Usage?
    /// The coding agents durable tasks can run, from the daemon.
    var agents: [AgentKind] = []
    /// Synced GitHub repositories from the project index.
    var projects: [Project] = LastSeen.load("projects") ?? []
    var projectsEpoch = 0
    var projectsPath: [ProjectRoute] = []
    var error: String?
    var loaded = LastSeen.load("tasks", as: [AgentTask].self) != nil
    /// the selected tab; a notification tap can switch it
    var tab: String = {
        #if DEBUG
        // Simulator testing: `-tab chat` opens on that tab.
        if let t = UserDefaults.standard.string(forKey: "tab") { return ["board": "agents", "quick": "agents", "today": "home", "tasks": "todos"][t] ?? t }
        if UserDefaults.standard.string(forKey: "note") != nil { return "notes" }
        #endif
        return "home"
    }()
    /// System, Dark or Light; this phone only, like the board's Appearance setting.
    var theme: String = UserDefaults.standard.string(forKey: "theme") ?? "System" {
        didSet { UserDefaults.standard.set(theme, forKey: "theme") }
    }
    /// jobs waiting for Hanz to review a filled application
    var jobsReview = 0
    /// site logins waiting for a Duo passcode
    var codeWanted = 0
    /// Board or List on the Agents tab
    var agentsMode: String = {
        #if DEBUG
        // Simulator testing: `-view list` (or chats) opens the Agents tab on its list.
        if let v = UserDefaults.standard.string(forKey: "view"), ["list", "chats"].contains(v) { return v.capitalized }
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
    var jobsPath: [Int] = {
        #if DEBUG
        // Simulator testing: `-job 12` opens that job.
        let j = UserDefaults.standard.integer(forKey: "job")
        if j > 0 { return [j] }
        #endif
        return []
    }()
    /// a tab for Browsers to bring to the front, from a job's Take over
    var browserTab: String? = {
        #if DEBUG
        // Simulator testing: `-browserTab t1` brings that tab to the front.
        return UserDefaults.standard.string(forKey: "browserTab")
        #else
        return nil
        #endif
    }()
    /// Neko fills the screen, in landscape
    var browserFull: Bool = {
        #if DEBUG
        // Simulator testing: `-browserFull YES` opens Browsers maximized.
        return UserDefaults.standard.bool(forKey: "browserFull")
        #else
        return false
        #endif
    }()
    var settingsPath: [String] = {
        #if DEBUG
        // Simulator testing: `-settingsSection Agents` opens that section.
        if let s = UserDefaults.standard.string(forKey: "settingsSection") { return [s] }
        #endif
        return []
    }()
    /// whether the selected tab has a task, note or conversation open, which hides the tab bar
    var pushed: Bool {
        switch tab {
        case "agents": !boardPath.isEmpty
        case "projects": !projectsPath.isEmpty
        case "home": !todayPath.isEmpty
        case "todos": !tasksPath.isEmpty
        case "notes": !notesPath.isEmpty
        case "jobs": !jobsPath.isEmpty
        case "browsers": browserFull
        case "settings": !settingsPath.isEmpty
        case "chat": !chatPath.isEmpty
        default: false
        }
    }

    /// to do.md, shared by Today and Tasks
    var todos: Todos? = LastSeen.load("todos")
    var today: Today? = LastSeen.load("today")
    var todosError: String?
    var todayError: String?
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
    private var tasksSeq = 0
    /// each feed counts its own misses, so one feed recovering can't hide another's outage
    private var tasksHealth = FetchHealth()
    private var todosHealth = FetchHealth()
    private var todayHealth = FetchHealth()
    private let presenter = AuthPresenter()
    private var authSession: ASWebAuthenticationSession?

    var api: API? { token.map(API.init) }

    /// Central API error handler: signs out on 401, suppresses cancellation noise, returns message otherwise.
    @discardableResult
    func handleError(_ error: Error) -> String? {
        if let e = error as? APIError, case .signedOut = e {
            signOut()
            return nil
        }
        if API.isCancellation(error) { return nil }
        return error.localizedDescription
    }

    func signIn() {
        guard case .signedOut = authState else { return }
        authState = .signingIn
        var url = URLComponents(url: Config.board, resolvingAgainstBaseURL: false)!
        url.queryItems = [URLQueryItem(name: "pair", value: UIDevice.current.name)]
        let session = ASWebAuthenticationSession(url: url.url!, callback: .customScheme("agents")) { [weak self] callback, err in
            Task { @MainActor in
                guard let self else { return }
                self.authSession = nil
                if let callback, let token = URLComponents(url: callback, resolvingAgainstBaseURL: false)?
                    .queryItems?.first(where: { $0.name == "token" })?.value, token.hasPrefix("dev_") {
                    Keychain.write(token)
                    self.authState = .signedIn(token: token)
                    self.error = nil
                } else if let err {
                    if (err as? ASWebAuthenticationSessionError)?.code == .canceledLogin {
                        self.authState = .signedOut(error: nil)
                    } else {
                        self.authState = .signedOut(error: err.localizedDescription)
                    }
                } else {
                    self.authState = .signedOut(error: "Sign-in returned an invalid callback. Please try again.")
                }
            }
        }
        session.presentationContextProvider = presenter
        session.prefersEphemeralWebBrowserSession = false
        authSession = session
        if !session.start() {
            authSession = nil
            authState = .signedOut(error: "Couldn't open the sign-in page.")
        }
    }

    func signOut() {
        Keychain.write(nil)
        authSession?.cancel()
        authSession = nil
        authState = .signedOut(error: nil)
        tasks = []
        projects = []
        todos = nil
        today = nil
        usage = nil
        agents = []
        lines = [:]
        connected = false
        streamRetry = 0
        jobsReview = 0
        codeWanted = 0
        loaded = false
        toast = nil
        error = nil
        todosError = nil
        todayError = nil
        boardPath = []
        projectsPath = []
        todayPath = []
        tasksPath = []
        notesPath = []
        chatPath = []
        jobsPath = []
        settingsPath = []
        openTask = nil
        openChannel = nil
        browserTab = nil
        browserFull = false
        channelOnScreen = nil
        lastRefresh = .distantPast
        tasksSeq += 1
        tasksHealth = FetchHealth()
        todosHealth = FetchHealth()
        todayHealth = FetchHealth()
        LastSeen.clear()
        PictureCache.clear()
    }

    func refresh() async {
        guard let api else { return }
        tasksSeq += 1
        let seq = tasksSeq
        do {
            let fetched = try await api.tasks()
            guard seq == tasksSeq, token != nil else { return }
            // The first fetch replaces what was cached in place; only later changes animate.
            var t = Transaction()
            t.disablesAnimations = !loaded
            withTransaction(t) { tasks = fetched }
            LastSeen.save(fetched, "tasks")
            error = nil
            tasksHealth.ok()
            loaded = true
            lastRefresh = Date()
        } catch APIError.signedOut {
            signOut()
            return
        } catch {
            if API.isCancellation(error) { return }
            self.error = tasksHealth.failed(error) ?? self.error
        }
    }

    func loadUsage() async -> String? {
        guard let api else { return "Signed out" }
        do {
            usage = try await api.usage()
            return nil
        } catch {
            return handleError(error)
        }
    }

    func loadAgents() async {
        guard agents.isEmpty, let api else { return }
        do {
            agents = try await api.agents()
        } catch {
            handleError(error)
        }
    }

    func loadProjects() async {
        guard let api else { return }
        do {
            let p = try await api.projects()
            projects = p
            LastSeen.save(p, "projects")
        } catch {
            handleError(error)
        }
    }

    func syncProjects() async -> String? {
        guard let api else { return "Signed out" }
        do {
            let p = try await api.syncProjects()
            projects = p
            LastSeen.save(p, "projects")
            return nil
        } catch {
            return handleError(error)
        }
    }

    func agentName(_ id: String) -> String {
        agents.first { $0.id == id }?.name ?? ["claude": "Claude", "codex": "Codex", "opencode": "OpenCode"][id] ?? id.capitalized
    }

    /// Run `body` and optionally refresh tasks; returns the error text, if any, for a toast.
    func run(refreshTasks: Bool = true, _ body: (API) async throws -> Void) async -> String? {
        guard let api else { return "Signed out" }
        do {
            try await body(api)
            if refreshTasks { await refresh() }
            return nil
        } catch {
            return handleError(error)
        }
    }

    var durable: [AgentTask] { tasks.filter { $0.durable && $0.hidden == 0 } }
    var visible: [AgentTask] { tasks.filter { $0.hidden == 0 } }
    var blockedCount: Int { tasks.filter { $0.status == .blocked }.count }

    /// The counts the More tab shows: jobs to review and logins waiting for a code.
    func pollBadges() async {
        var tick = 0
        while !Task.isCancelled {
            guard let api else { return }
            if tick % 2 == 0 {
                do {
                    let j = try await api.jobs()
                    jobsReview = j.jobs.filter { $0.stage == "review" }.count
                } catch {
                    handleError(error)
                    if token == nil { return }
                }
            }
            do {
                let l = try await api.logins()
                codeWanted = l.sites.filter(\.waitingForCode).count
            } catch {
                handleError(error)
                if token == nil { return }
            }
            tick += 1
            try? await Task.sleep(for: .seconds(30))
        }
    }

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
            tasksSeq += 1
            var byId = Dictionary(tasks.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            for t in p.tasks ?? [] { byId[t.id] = t }
            tasks = byId.values.sorted { $0.id > $1.id }
        case "line":
            if let id = p.id, let l = p.line { lines[id] = l }
        case "todos":
            todosEpoch += 1
        case "notes":
            notesEpoch += 1
        case "projects":
            projectsEpoch += 1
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
            todosError = nil
            todosHealth.ok()
        } catch APIError.signedOut {
            signOut()
        } catch {
            if API.isCancellation(error) { return }
            todosError = todosHealth.failed(error) ?? todosError
        }
    }

    func loadToday() async {
        guard let api else { return }
        do {
            let t = try await api.today()
            today = t
            LastSeen.save(t, "today")
            todayError = nil
            todayHealth.ok()
        } catch APIError.signedOut {
            signOut()
            return
        } catch {
            if API.isCancellation(error) { return }
            todayError = todayHealth.failed(error) ?? todayError
        }
        if todos == nil { await loadTodos() }
    }

    private func patch(_ t: Todo, _ change: (inout Todo) -> Void) {
        if let i = todos?.items.firstIndex(where: { $0.key == t.key }) { change(&todos!.items[i]) }
        if let i = today?.todos.firstIndex(where: { $0.key == t.key }) { change(&today!.todos[i]) }
    }

    /// A line at the bottom of the screen for 4s, with an undo when there is one.
    struct Toast: Equatable {
        let id = UUID()
        let text: String
        let undo: (() -> Void)?
        static func == (a: Toast, b: Toast) -> Bool { a.id == b.id }
    }
    var toast: Toast?

    func show(_ text: String, undo: (() -> Void)? = nil) {
        withAnimation(.snappy) { toast = Toast(text: text, undo: undo) }
    }

    func editTodo(_ t: Todo, _ edit: [String: Any], optimistic: ((inout Todo) -> Void)? = nil) {
        if edit["delete"] as? Bool == true { return deleteTodo(t) }
        let ticking = edit["tick"] as? Bool == true
        if let optimistic { withAnimation(.smooth(duration: 0.25)) { patch(t, optimistic) } }
        Task { [weak self] in
            guard let self, let api = self.api else { return }
            do {
                try await api.editTodo(t.target, edit)
                if ticking {
                    self.show("Done") { [weak self] in self?.editTodo(t, ["untick": true]) { $0.done = false } }
                }
            } catch {
                if let msg = self.handleError(error) {
                    self.todosError = msg
                    self.show(msg)
                }
            }
            await self.reloadTodos()
        }
    }

    /// Deletes a todo; undo saves the note's earlier text, merged with anything since.
    private func deleteTodo(_ t: Todo) {
        withAnimation(.smooth(duration: 0.25)) {
            todos?.items.removeAll { $0.key == t.key }
            today?.todos.removeAll { $0.key == t.key }
        }
        Task { [weak self] in
            guard let self, let api = self.api else { return }
            let before = try? await api.note(t.path)
            do { try await api.editTodo(t.target, ["delete": true]) } catch {
                if let msg = self.handleError(error) {
                    self.todosError = msg
                    self.show(msg)
                }
                await self.reloadTodos()
                return
            }
            await self.reloadTodos()
            let after = try? await api.note(t.path)
            guard let before, let after else { return self.show("Deleted") }
            self.show("Deleted") { [weak self] in
                Task {
                    do { _ = try await api.saveNote(t.path, base: after.text, version: after.version, text: before.text) } catch {
                        if let msg = self?.handleError(error) {
                            self?.todosError = msg
                            self?.show(msg)
                        }
                    }
                    await self?.reloadTodos()
                }
            }
        }
    }

    /// `items` with `t` and the lines under it taken out and put into `list`, above `before` or at its end.
    static func relocated(_ items: [Todo], _ t: Todo, to list: String, before: Todo?) -> [Todo] {
        guard let s = items.firstIndex(where: { $0.key == t.key }) else { return items }
        var e = s + 1
        while e < items.count, (items[e].indent ?? 0) > (t.indent ?? 0) { e += 1 }
        var rest = items
        var block = Array(rest[s..<e])
        rest.removeSubrange(s..<e)
        for i in block.indices {
            var h = block[i].heading ?? []
            if h.isEmpty { h = [list] } else { h[h.count - 1] = list }
            block[i].heading = list.isEmpty ? [] : h
        }
        let at = before.flatMap { b in rest.firstIndex { $0.key == b.key } }
            ?? rest.lastIndex { $0.section == list }.map { $0 + 1 } ?? rest.count
        rest.insert(contentsOf: block, at: at)
        return rest
    }

    /// Moves a todo, with its sub-items, above `before` or to the end of `list`.
    func moveTodo(_ t: Todo, to list: String, before: Todo?) {
        guard let d = todos else { return }
        let moved = Self.relocated(d.items, t, to: list, before: before)
        if moved.map(\.key) == d.items.map(\.key) && t.section == list { return }
        withAnimation(.smooth(duration: 0.25)) { todos?.items = moved }
        Task {
            guard let api else { return }
            do {
                try await api.moveTodo(t.target, list: list, before: before?.target, version: d.version)
            } catch APIError.stale {
                await loadTodos()
                let items = todos?.items ?? []
                let same = { (x: Todo) in items.first { $0.text == x.text && $0.section == x.section } }
                if let fresh = same(t) {
                    do {
                        try await api.moveTodo(fresh.target, list: list, before: before.flatMap(same)?.target, version: todos?.version)
                    } catch {
                        if let msg = handleError(error) { todosError = msg }
                    }
                }
            } catch {
                if let msg = handleError(error) { todosError = msg }
            }
            await reloadTodos()
        }
    }

    /// "Move to…": the end of `list`, which is made when it's new.
    func moveUnder(_ t: Todo, _ list: String) {
        guard let d = todos, list != t.section else { return }
        withAnimation(.smooth(duration: 0.25)) {
            if !d.headings.contains(list) { todos?.headings.append(list) }
            todos?.items = Self.relocated(d.items, t, to: list, before: nil)
        }
        Task {
            do { try await api?.editTodo(t.target, ["move_under": list]) } catch {
                if let msg = handleError(error) { todosError = msg }
            }
            await reloadTodos()
        }
    }

    /// Adds, renames, deletes or moves a list: op is add, rename, delete or move.
    func listOp(_ op: String, _ name: String, to: String? = nil, before: String? = nil) {
        withAnimation(.smooth(duration: 0.25)) {
            guard var d = todos else { return }
            switch op {
            case "add":
                d.headings.append(name)
            case "rename":
                guard let to, let i = d.headings.firstIndex(of: name) else { break }
                d.headings[i] = to
                for j in d.items.indices where d.items[j].section == name {
                    var h = d.items[j].heading ?? []
                    if !h.isEmpty { h[h.count - 1] = to }
                    d.items[j].heading = h
                }
            case "delete":
                d.headings.removeAll { $0 == name }
                d.items.removeAll { $0.section == name }
            case "move":
                d.headings.removeAll { $0 == name }
                d.headings.insert(name, at: before.flatMap { d.headings.firstIndex(of: $0) } ?? d.headings.count)
            default: break
            }
            todos = d
        }
        Task {
            do { _ = try await api?.lists(op, name: name, to: to, before: before) } catch {
                if let msg = handleError(error) { todosError = msg }
            }
            await reloadTodos()
        }
    }

    /// Takes a mail off Today, and archives it in Gmail when allowed.
    func archiveMail(_ id: String) {
        withAnimation(.smooth(duration: 0.25)) { today?.inbox.removeAll { $0.id == id } }
        Task {
            do {
                let archived = try await api?.archiveMail(id) ?? false
                show(archived ? "Archived" : "Removed from Home")
            } catch {
                if let msg = handleError(error) {
                    todayError = msg
                    show(msg)
                }
                await loadToday()
            }
        }
    }

    func runTodo(_ t: Todo) {
        patch(t) { $0.task = LinkedTask(id: 0, status: .queued, kind: nil, title: nil, progress: nil) }
        Task {
            do { try await api?.runTodo(t.target) } catch {
                if let msg = handleError(error) {
                    todosError = msg
                    show(msg)
                }
            }
            await reloadTodos()
            await refresh()
        }
    }

    func addTodo(_ raw: String, under: String) {
        let (text, due) = parseDue(raw)
        guard !text.isEmpty else { return }
        Task {
            do { try await api?.addTodo(text, under: under.isEmpty ? nil : under, fields: due.map { ["due": $0] }) } catch {
                if let msg = handleError(error) {
                    todosError = msg
                    show(msg)
                }
            }
            await reloadTodos()
        }
    }

    func reloadTodos() async {
        await loadTodos()
        if today != nil { await loadToday() }
    }
}

/// What the app last showed, cached as JSON files in `cachesDirectory/LastSeen` with an LRU
/// cap of 20 entries so UserDefaults stays small. Cleared on sign-out.
enum LastSeen {
    private static let legacyPrefix = "lastSeen."
    private static let maxEntries = 20
    private static let decoder = JSONDecoder()
    private static let encoder = JSONEncoder()

    private static var dir: URL {
        let base = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        return base.appendingPathComponent("LastSeen", isDirectory: true)
    }

    private static func fileURL(for key: String) -> URL {
        let safe = key.addingPercentEncoding(withAllowedCharacters: .alphanumerics.union(CharacterSet(charactersIn: ".-_")))
            ?? String(key.hashValue)
        return dir.appendingPathComponent("\(safe).json")
    }

    static func load<T: Decodable>(_ key: String, as type: T.Type = T.self) -> T? {
        let url = fileURL(for: key)
        guard let data = try? Data(contentsOf: url) else { return nil }
        try? FileManager.default.setAttributes([.modificationDate: Date()], ofItemAtPath: url.path)
        return try? decoder.decode(T.self, from: data)
    }

    static func save<T: Encodable>(_ value: T, _ key: String) {
        guard let data = try? encoder.encode(value) else { return }
        let fm = FileManager.default
        let folder = dir
        try? fm.createDirectory(at: folder, withIntermediateDirectories: true)
        let url = fileURL(for: key)
        try? data.write(to: url, options: .atomic)
        prune(in: folder)
    }

    private static func prune(in folder: URL) {
        let fm = FileManager.default
        guard let urls = try? fm.contentsOfDirectory(
            at: folder,
            includingPropertiesForKeys: [.contentModificationDateKey],
            options: [.skipsHiddenFiles]
        ), urls.count > maxEntries else { return }
        let sorted = urls.sorted { a, b in
            let da = (try? a.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
            let db = (try? b.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
            return da > db
        }
        for stale in sorted.dropFirst(maxEntries) {
            try? fm.removeItem(at: stale)
        }
    }

    static func clear() {
        try? FileManager.default.removeItem(at: dir)
        for key in UserDefaults.standard.dictionaryRepresentation().keys where key.hasPrefix(legacyPrefix) {
            UserDefaults.standard.removeObject(forKey: key)
        }
    }
}

/// Whether a feed should say neo can't be reached. A phone drops the odd request, so that
/// waits for three misses in a row; any other error shows at once. One per feed.
struct FetchHealth {
    private var misses = 0

    mutating func ok() { misses = 0 }

    /// The text to show for this failure, or nil to stay quiet for now.
    mutating func failed(_ error: Error) -> String? {
        if API.isCancellation(error) { return nil }
        guard let e = error as? APIError, case .unreachable = e else { return error.localizedDescription }
        misses += 1
        return misses >= 3 ? error.localizedDescription : nil
    }
}
