import SwiftUI
import UserNotifications

/// Push notifications from the daemon: neo's chat messages, and tasks that need an answer.
/// The delegate owns the model so APNs callbacks and notification taps can reach it.
final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    let model = AppModel()

    func application(_ application: UIApplication, didFinishLaunchingWithOptions _: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        return true
    }

    func application(_ application: UIApplication, supportedInterfaceOrientationsFor window: UIWindow?) -> UIInterfaceOrientationMask {
        MainActor.assumeIsolated { model.browserFull ? .landscapeRight : .portrait }
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
        Task { await model.registerPush(hex) }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        print("[push] registration failed: \(error.localizedDescription)")
    }

    /// Banners while the app is open, except a channel's messages while that channel is on screen.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async
        -> UNNotificationPresentationOptions {
        let room = notification.request.content.userInfo["room"] as? String
        let onScreen = await MainActor.run { room != nil && model.tab == "chat" && model.channelOnScreen == room }
        return onScreen ? [] : [.banner, .list, .sound]
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let info = response.notification.request.content.userInfo
        await MainActor.run {
            if let id = (info["task"] as? NSNumber)?.intValue {
                model.tab = "agents"
                model.openTask = id
            } else if let id = (info["job"] as? NSNumber)?.intValue {
                model.tab = "jobs"
                model.jobsPath = [id]
            } else if info["chat"] as? Bool == true {
                model.tab = "chat"
                model.openChannel = info["room"] as? String
            }
        }
    }
}

extension AppModel {
    /// Ask once for permission, then (re)register; iOS hands back the same token unless it changed.
    func enablePush() async {
        let center = UNUserNotificationCenter.current()
        guard (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) == true else { return }
        UIApplication.shared.registerForRemoteNotifications()
        try? await center.setBadgeCount(0)
    }

    func registerPush(_ token: String) async {
        #if DEBUG
        let sandbox = true // Xcode builds get development tokens
        #else
        let sandbox = false
        #endif
        do { try await api?.registerPush(token, sandbox: sandbox) } catch { print("[push] couldn't register with neo: \(error.localizedDescription)") }
    }
}
