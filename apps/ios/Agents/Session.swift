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
        if let t = UserDefaults.standard.string(forKey: "tab") { return t }
        #endif
        return "board"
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
    var quickPath: [Int] = []
    var chatPath: [ChannelRef] = []
    /// whether the selected tab has a task or conversation open, which hides the tab bar
    var pushed: Bool {
        switch tab {
        case "board": !boardPath.isEmpty
        case "quick": !quickPath.isEmpty
        default: !chatPath.isEmpty
        }
    }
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
        usage = nil
        agents = []
        loaded = false
        LastSeen.clear()
    }

    func refresh() async {
        guard let api else { return }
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
    var quick: [AgentTask] { tasks.filter { !$0.durable && $0.hidden == 0 } }
    var blockedCount: Int { tasks.filter { $0.status == .blocked }.count }
    var quickLive: Int { quick.filter { $0.status.live }.count }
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
