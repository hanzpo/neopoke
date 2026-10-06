import SwiftUI

@main
struct AgentsApp: App {
    @UIApplicationDelegateAdaptor private var delegate: AppDelegate
    private var model: AppModel { delegate.model }

    var body: some Scene {
        WindowGroup {
            Root()
                // Paint behind everything, keyboard area included: the floating keyboard's
                // rounded corners otherwise show the window's black through.
                .background { Color.bg.ignoresSafeArea() }
                .onAppear {
                    for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
                        scene.windows.forEach { $0.backgroundColor = UIColor(Color.bg) }
                    }
                }
                .environment(model)
                .preferredColorScheme(.dark)
                .tint(.gOrange)
        }
    }
}

struct Root: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase

    var body: some View {
        Group {
            if model.token == nil {
                SignInView().transition(.opacity)
            } else {
                Tabs().transition(.opacity.combined(with: .scale(scale: 0.98)))
            }
        }
        .animation(.smooth(duration: 0.35), value: model.token == nil)
        // Poll while the app is open; the board does the same.
        .task(id: "\(phase == .active)-\(model.token ?? "")") {
            guard phase == .active, model.token != nil else { return }
            while !Task.isCancelled {
                await model.refresh()
                try? await Task.sleep(for: .seconds(3))
            }
        }
        // Once signed in, and on each launch, so the daemon always has the current push token.
        .task(id: model.token) {
            #if DEBUG
            // Simulator testing signs in with `-deviceToken`; the permission alert would
            // leave the app inactive, and it only polls while active.
            if UserDefaults.standard.string(forKey: "deviceToken") != nil { return }
            #endif
            if model.token != nil { await model.enablePush() }
        }
    }
}

struct Tabs: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        // Spot a tap on the tab that's already showing; the chat answers it by jumping to the bottom.
        TabView(selection: Binding(get: { model.tab }, set: { tab in
            if tab == model.tab && tab == "chat" { model.chatReselect += 1 }
            model.tab = tab
        })) {
            Tab("Board", systemImage: "rectangle.split.3x1", value: "board") { BoardView() }
                .badge(model.blockedCount)
            Tab("Quick jobs", systemImage: "bolt", value: "quick") { QuickJobsView() }
                .badge(model.quickLive)
            Tab("Chat", systemImage: "bubble.left.and.bubble.right", value: "chat") { ChannelsView() }
        }
        .sensoryFeedback(.selection, trigger: model.tab)
        // neo's relays end with a board link to the task; open it here rather than in Safari.
        .environment(\.openURL, OpenURLAction { url in
            guard url.host() == "agents.hanzpo.com",
                  let id = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "task" })?.value.flatMap(Int.init)
            else { return .systemAction }
            model.tab = "board"
            model.openTask = id
            return .handled
        })
    }
}

struct SignInView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var shown = false

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Spacer()
            VStack(alignment: .leading, spacing: 14) {
            Text("hp").font(.system(size: 26, weight: .semibold, design: .serif)).foregroundStyle(Color.fgStrong)
                .frame(width: 56, height: 56)
                .background(Color.bgSidebar, in: RoundedRectangle(cornerRadius: 13))
                .overlay(RoundedRectangle(cornerRadius: 13).strokeBorder(Color.line))
            Text("Sign in to agents").font(.title2.weight(.semibold)).foregroundStyle(Color.fgStrong)
            Text("Everything neo and Claude are working on. Sign in with the Google account neo knows. The phone needs Tailscale on to reach neo.")
                .foregroundStyle(Color.fg2)
            Button {
                model.signIn()
            } label: {
                Text("Sign in with Google").fontWeight(.semibold).frame(maxWidth: .infinity).padding(.vertical, 12)
            }
            .buttonStyle(.borderedProminent)
            .foregroundStyle(Color.bg)
            if let e = model.error { Text(e).font(.footnote).foregroundStyle(Color.gRed).transition(.opacity) }
            }
            // Rise in on first show rather than appearing all at once.
            .opacity(shown ? 1 : 0)
            .offset(y: shown || reduceMotion ? 0 : 14)
            Spacer()
        }
        .onAppear { withAnimation(.smooth(duration: 0.6).delay(0.05)) { shown = true } }
        .animation(.smooth, value: model.error)
        .padding(24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.bg)
    }
}
