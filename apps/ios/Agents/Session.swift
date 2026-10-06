import AuthenticationServices
import Foundation
import Observation
import Security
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
        // Simulator testing: `simctl launch ... -deviceToken dev_...` skips the Safari sign-in.
        if let t = UserDefaults.standard.string(forKey: "deviceToken"), t.hasPrefix("dev_") { return t }
        #endif
        return Keychain.read()
    }()
    var tasks: [AgentTask] = []
    var usage: Usage?
    var error: String?
    var loaded = false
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
        loaded = false
    }

    func refresh() async {
        guard let api else { return }
        do {
            tasks = try await api.tasks()
            error = nil
            loaded = true
        } catch APIError.signedOut {
            signOut()
        } catch {
            self.error = error.localizedDescription
        }
        usage = try? await api.usage()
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
