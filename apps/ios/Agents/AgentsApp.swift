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
                        scene.windows.forEach {
                            $0.backgroundColor = UIColor(Color.bg)
                            $0.tintColor = UIColor(Color.accent)
                        }
                    }
                }
                .environment(model)
                .preferredColorScheme(.dark)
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
        TabView(selection: Binding(get: { model.tab }, set: { model.tab = $0 })) {
            Tab(value: "today") { TodayView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "agents") { BoardView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "tasks") { TasksView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "notes") { NotesView().toolbarVisibility(.hidden, for: .tabBar) }
            Tab(value: "chat") { ChannelsView().toolbarVisibility(.hidden, for: .tabBar) }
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
                    .padding(.bottom, model.pushed ? 12 : 66)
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
            guard url.host() == "agents.hanzpo.com",
                  let id = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "task" })?.value.flatMap(Int.init)
            else { return .systemAction }
            model.tab = "agents"
            model.openTask = id
            return .handled
        })
    }
}

/// What just happened, for 5s, with an undo when there is one.
struct ToastBar: View {
    let toast: AppModel.Toast
    @Environment(AppModel.self) private var model

    var body: some View {
        HStack(spacing: 16) {
            Text(toast.text).font(.inter(14, .medium)).foregroundStyle(Color.text1).lineLimit(2)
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
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 4)
        .frame(minHeight: 44)
        .background(Color.pop, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 22, style: .continuous).strokeBorder(Color.line3))
        .padding(.horizontal, 20)
        .task {
            try? await Task.sleep(for: .seconds(5))
            close()
        }
    }

    private func close() {
        if model.toast == toast { withAnimation(.snappy) { model.toast = nil } }
    }
}

struct TabBar: View {
    @Environment(AppModel.self) private var model
    let compose: () -> Void

    private let tabs: [(id: String, name: String, icon: String)] = [
        ("today", "Today", "calendar"),
        ("agents", "Agents", "rectangle.split.3x1.fill"),
        ("tasks", "Tasks", "checkmark.circle.fill"),
        ("notes", "Notes", "doc.text.fill"),
        ("chat", "Chat", "bubble.left.and.bubble.right.fill"),
    ]

    var body: some View {
        HStack(spacing: 8) {
            HStack(spacing: 0) {
                ForEach(tabs, id: \.id) { tab in
                    let on = model.tab == tab.id
                    Button {
                        // A tap on the tab that's already showing; the chat answers it by jumping to the bottom.
                        if on && tab.id == "chat" { model.chatReselect += 1 }
                        model.tab = tab.id
                    } label: {
                        Image(systemName: tab.icon)
                            .font(.system(size: 19, weight: .medium))
                            .foregroundStyle(Color.text1)
                            .frame(width: 56, height: 46)
                            .background(on ? Color.white.opacity(0.08) : Color.clear, in: Capsule())
                            .overlay(alignment: .topTrailing) { badge(tab.id) }
                            .contentShape(Capsule())
                    }
                    .accessibilityLabel(tab.name)
                    .accessibilityAddTraits(on ? .isSelected : [])
                }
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

    @ViewBuilder private func badge(_ tab: String) -> some View {
        let n = tab == "agents" ? model.blockedCount : 0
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
}

struct SignInView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        VStack(spacing: 0) {
            Image("Mark").resizable().scaledToFit()
                .frame(width: 56, height: 56)
                .clipShape(.rect(cornerRadius: 13, style: .continuous))
            Text("Sign in to agents").font(.inter(20, .semibold)).tracking(-0.3).foregroundStyle(Color.text1)
                .padding(.top, 24)
            Text("Use the Google account neo knows.").font(.inter(15)).foregroundStyle(Color.text3)
                .padding(.top, 6)
            Button {
                model.signIn()
            } label: {
                Text("Continue with Google").font(.inter(15, .medium)).foregroundStyle(Color.white)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Color.tIndigo, in: Capsule())
            }
            .buttonStyle(.plain)
            .padding(.top, 28)
            if let e = model.error {
                Text(e).font(.inter(13)).foregroundStyle(Color.tRed).multilineTextAlignment(.center)
                    .padding(.top, 14)
                    .transition(.opacity)
            }
        }
        .frame(maxWidth: 300)
        .animation(.smooth, value: model.error)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.bg)
    }
}
