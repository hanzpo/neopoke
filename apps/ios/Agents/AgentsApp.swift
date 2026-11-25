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
                .onChange(of: model.theme, initial: true) {
                    let style: UIUserInterfaceStyle = model.theme == "Dark" ? .dark : model.theme == "Light" ? .light : .unspecified
                    for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
                        scene.windows.forEach {
                            $0.backgroundColor = UIColor(Color.bg)
                            $0.tintColor = UIColor(Color.accent)
                            $0.overrideUserInterfaceStyle = style
                        }
                    }
                }
                .environment(model)
                .tint(.accent)
                .font(.inter(15))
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
                Tabs().transition(.opacity)
            }
        }
        .animation(.smooth(duration: 0.35), value: model.token == nil)
        // Poll while the app is open, slower while the stream pushes changes; the board does the same.
        .task(id: "\(phase == .active)-\(model.token ?? "")") {
            guard phase == .active, model.token != nil else { return }
            await model.poll()
        }
        .task(id: "live-\(phase == .active)-\(model.token ?? "")") {
            guard phase == .active, model.token != nil else { return }
            await model.live()
        }
        .task(id: "badges-\(phase == .active)-\(model.token ?? "")") {
            guard phase == .active, model.token != nil else { return }
            await model.pollBadges()
        }
        // Once signed in, and on each launch, so the daemon always has the current push token.
        .task(id: model.token) {
            #if DEBUG
            // Simulator testing signs in with `-deviceToken` or `-demo`; the permission alert
            // would leave the app inactive, and it only polls while active.
            if Demo.on || UserDefaults.standard.string(forKey: "deviceToken") != nil { return }
            #endif
            if model.token != nil { await model.enablePush() }
        }
    }
}

struct Tabs: View {
    @Environment(AppModel.self) private var model
    @State private var creating: Bool = {
        #if DEBUG
        // Simulator testing: `-sheet new` opens the new-task sheet on launch.
        return UserDefaults.standard.string(forKey: "sheet") == "new"
        #else
        return false
        #endif
    }()

    var body: some View {
        TabView(selection: Binding(get: { AppSection.extra.contains { $0.id == model.tab } ? "more" : model.tab }, set: { model.tab = $0 })) {
            Tab(value: "home") { TodayView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "agents") { BoardView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "todos") { TasksView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "chat") { ChannelsView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "more") { MoreTab().toolbarVisibility(.hidden, for: .tabBar) }
        }
        .overlay(alignment: .bottom) {
            if !model.pushed {
                TabBar { creating = true }
                    .transition(.opacity.combined(with: .offset(y: 12)))
            }
        }
        .overlay(alignment: .bottom) {
            if let t = model.toast {
                ToastBar(toast: t)
                    .padding(.bottom, model.pushed ? 100 : 66)
                    .transition(.opacity.combined(with: .offset(y: 8)))
                    .id(t.id)
            }
        }
        .animation(.smooth(duration: 0.25), value: model.pushed)
        .ignoresSafeArea(.keyboard)
        .sensoryFeedback(.selection, trigger: model.tab)
        .sheet(isPresented: $creating) { NewTaskView() }
        // neo's relays end with a board link to the task; open it here rather than in Safari.
        .environment(\.openURL, OpenURLAction { url in
            guard ["hq.hanzpo.com", "home.hanzpo.com"].contains(url.host() ?? ""),
                  let id = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "task" })?.value.flatMap(Int.init)
            else { return .systemAction }
            model.tab = "agents"
            model.openTask = id
            return .handled
        })
        #if DEBUG
        .task {
            // Simulator testing: `-demoToast "Archived"` shows a toast once the app is up.
            guard let t = UserDefaults.standard.string(forKey: "demoToast") else { return }
            try? await Task.sleep(for: .seconds(1))
            model.show(t)
        }
        #endif
    }
}

/// What just happened, for 4s (held while touched), with an undo when there is one.
/// Swipe it down or tap the X to dismiss it sooner.
struct ToastBar: View {
    let toast: AppModel.Toast
    @Environment(AppModel.self) private var model
    @State private var drag: CGFloat = 0
    @State private var held = false

    var body: some View {
        HStack(spacing: 12) {
            Text(toast.text).font(.inter(14, .medium)).foregroundStyle(Color.text1).lineLimit(2)
            Spacer(minLength: 0)
            if let undo = toast.undo {
                Button {
                    undo()
                    close()
                } label: {
                    Text("Undo").font(.inter(14, .semibold)).foregroundStyle(Color.link)
                        .frame(minHeight: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
            Button(action: close) {
                Image(systemName: "xmark").font(.system(size: 12, weight: .semibold)).foregroundStyle(Color.text3)
                    .frame(width: 32, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Dismiss")
            .padding(.trailing, -8)
        }
        .padding(.leading, 16)
        .padding(.trailing, 12)
        .frame(minHeight: 44)
        .background(Color.pop, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 22, style: .continuous).strokeBorder(Color.line3))
        .fixedSize(horizontal: false, vertical: true)
        .frame(maxWidth: 420)
        .padding(.horizontal, 20)
        .offset(y: max(0, drag))
        .opacity(1 - Double(max(0, drag)) / 160)
        .simultaneousGesture(
            DragGesture(minimumDistance: 0)
                .onChanged { v in
                    held = true
                    drag = v.translation.height
                }
                .onEnded { v in
                    held = false
                    if v.translation.height > 24 || v.predictedEndTranslation.height > 80 {
                        close()
                    } else {
                        withAnimation(.snappy(duration: 0.2)) { drag = 0 }
                    }
                }
        )
        .task(id: held) {
            guard !held else { return }
            try? await Task.sleep(for: .seconds(4))
            close()
        }
    }

    private func close() {
        if model.toast == toast { withAnimation(.easeOut(duration: 0.2)) { model.toast = nil } }
    }
}

/// The sections that don't fit in the tab bar.
enum AppSection {
    static let main: [(id: String, name: String, icon: String)] = [
        ("home", "Home", "house.fill"),
        ("agents", "Agents", "rectangle.split.3x1.fill"),
        ("todos", "To-dos", "checkmark.circle.fill"),
        ("chat", "Chat", "bubble.left.and.bubble.right.fill"),
    ]
    static let extra: [(id: String, name: String, icon: String)] = [
        ("projects", "Projects", "folder.fill"),
        ("notes", "Notes", "doc.text.fill"),
        ("jobs", "Jobs", "briefcase.fill"),
        ("drop.fill"),
        ("browsers", "Browsers", "globe"),
        ("settings", "Settings", "gearshape.fill"),
    ]
}

extension AppModel {
    func badge(_ tab: String) -> Int {
        switch tab {
        case "agents": blockedCount
        case "jobs": jobsReview
        case "browsers": codeWanted
        case "more": jobsReview + codeWanted
        default: 0
        }
    }
}

struct TabBar: View {
    @Environment(AppModel.self) private var model
    let compose: () -> Void

    var body: some View {
        let extra = AppSection.extra.first { $0.id == model.tab }
        HStack(spacing: 8) {
            HStack(spacing: 0) {
                ForEach(AppSection.main, id: \.id) { tab in
                    button(tab.id, tab.name, tab.icon, on: model.tab == tab.id, badge: model.badge(tab.id))
                }
                button("more", "More", extra?.icon ?? "ellipsis", on: model.tab == "more" || extra != nil, badge: model.badge("more"))
            }
            .padding(4)
            .background(Color.pop, in: Capsule())
            .overlay(Capsule().strokeBorder(Color.line2))
            Button(action: compose) {
                Image(systemName: "square.and.pencil")
                    .font(.system(size: 20, weight: .medium))
                    .foregroundStyle(Color.text1)
                    .offset(x: 1, y: -1)
                    .frame(width: 54, height: 54)
                    .background(Color.pop, in: Circle())
                    .overlay(Circle().strokeBorder(Color.line2))
                    .contentShape(Circle())
            }
            .accessibilityLabel("New task")
        }
        .buttonStyle(.plain)
        .padding(.bottom, -4)
    }

    private func button(_ id: String, _ name: String, _ icon: String, on: Bool, badge n: Int) -> some View {
        Button {
            // A tap on the tab that's already showing; the chat answers it by jumping to the bottom.
            if on && id == "chat" { model.chatReselect += 1 }
            model.tab = id
        } label: {
            Image(systemName: icon)
                .font(.system(size: 19, weight: .medium))
                .foregroundStyle(Color.text1)
                .frame(width: 56, height: 46)
                .background(on ? Color.ink(0.08) : Color.clear, in: Capsule())
                .overlay(alignment: .topTrailing) {
                    if n > 0 {
                        Text("\(n)")
                            .font(.inter(10, .semibold)).monospacedDigit()
                            .foregroundStyle(Color.white)
                            .padding(.horizontal, 4)
                            .frame(minWidth: 16, minHeight: 16)
                            .background(Color.tIndigo, in: Capsule())
                            .offset(x: -6, y: 5)
                    }
                }
                .contentShape(Capsule())
        }
        .accessibilityLabel(name)
        .accessibilityAddTraits(on ? .isSelected : [])
    }
}

/// The More tab: its list, or the section picked from it.
struct MoreTab: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        switch model.tab {
        case "projects": ProjectsView()
        case "notes": NotesView()
        case "jobs": JobsView()
        case "browsers": BrowsersView()
        case "settings": SettingsView()
        default: MoreView()
        }
    }
}

/// Notes, Jobs, Browsers and Settings: the sections past the tab bar.
struct MoreView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        VStack(spacing: 0) {
            ScreenHeader(title: "More") { EmptyView() }
            List {
                ForEach(AppSection.extra, id: \.id) { s in
                    Button { model.tab = s.id } label: {
                        HStack(spacing: 14) {
                            Image(systemName: s.icon).font(.system(size: 16, weight: .medium)).foregroundStyle(Color.text3)
                                .frame(width: 22)
                            Text(s.name).font(.inter(16, .medium)).foregroundStyle(Color.text1)
                            Spacer(minLength: 0)
                            let n = model.badge(s.id)
                            if n > 0 {
                                Text("\(n)").font(.inter(14)).monospacedDigit().foregroundStyle(Color.text3)
                            }
                            Image(systemName: "chevron.right").font(.system(size: 12, weight: .semibold)).foregroundStyle(Color.text4)
                        }
                        .frame(height: 48)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .plainRow(horizontal: 20)
                }
            }
            .plainList()
        }
        .background(Color.bg)
    }
}

struct SignInView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        VStack(spacing: 0) {
            Image("Mark").resizable().scaledToFit()
                .frame(width: 56, height: 56)
                .clipShape(.rect(cornerRadius: 13, style: .continuous))
            Text("Sign in to Neopoke").font(.inter(20, .semibold)).tracking(-0.3).foregroundStyle(Color.text1)
                .padding(.top, 24)
            Text("Use the Google account neo knows.").font(.inter(15)).foregroundStyle(Color.text3)
                .padding(.top, 6)
            Button {
                model.signIn()
            } label: {
                HStack(spacing: 8) {
                    if model.isSigningIn {
                        ProgressView().tint(.white).controlSize(.small)
                    }
                    Text(model.isSigningIn ? "Signing in…" : "Continue with Google")
                        .font(.inter(15, .medium)).foregroundStyle(Color.white)
                }
                .frame(maxWidth: .infinity)
                .frame(height: 44)
                .background(Color.tIndigo.opacity(model.isSigningIn ? 0.6 : 1), in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(model.isSigningIn)
            .padding(.top, 28)
            if let e = model.authError {
                Text(e).font(.inter(13)).foregroundStyle(Color.tRed).multilineTextAlignment(.center)
                    .padding(.top, 14)
                    .transition(.opacity)
            }
        }
        .frame(maxWidth: 300)
        .animation(.smooth, value: model.authError)
        .animation(.smooth, value: model.isSigningIn)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.bg)
    }
}
