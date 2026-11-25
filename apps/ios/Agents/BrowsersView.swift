import SwiftUI
import WebKit

/// The box's Chrome through Neko, over the tabs Hanz cares about; and the sites neo logs itself into.
struct BrowsersView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var mode: String = {
        #if DEBUG
        // Simulator testing: `-browsersMode Logins` opens Site logins.
        return UserDefaults.standard.string(forKey: "browsersMode") == "Logins" ? "Site logins" : "Tabs"
        #else
        return "Tabs"
        #endif
    }()
    @State private var tabs: [BrowserTab]?
    @State private var error: String?
    @State private var health = FetchHealth()
    @State private var current: String?
    @State private var width: CGFloat = 0
    @State private var showBackground: Bool = {
        #if DEBUG
        // Simulator testing: `-browserBackground YES` lists the background tabs too.
        return UserDefaults.standard.bool(forKey: "browserBackground")
        #else
        return false
        #endif
    }()

    var body: some View {
        let full = model.browserFull
        VStack(spacing: 0) {
            if !full {
                ScreenHeader(title: "Browsers") {
                    if mode == "Tabs" {
                        HeaderButtons {
                            Button { model.browserFull = true } label: { HeaderIcon(name: "arrow.up.left.and.arrow.down.right") }
                                .accessibilityLabel("Maximize")
                            Button { newTab() } label: { HeaderIcon(name: "plus") }
                                .accessibilityLabel("New tab")
                        }
                    }
                }
                FilterPills(items: ["Tabs", "Site logins"], selection: $mode)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
            }
            if mode == "Tabs" {
                NekoViewer()
                    .clipShape(RoundedRectangle(cornerRadius: full ? 0 : 6, style: .continuous))
                    .overlay {
                        if !full { RoundedRectangle(cornerRadius: 6, style: .continuous).strokeBorder(Color.line2) }
                    }
                    .frame(maxWidth: .infinity, maxHeight: full ? .infinity : nil)
                    .frame(height: full ? nil : max(0, width - 16) * 10 / 16)
                    .padding(.horizontal, full ? 0 : 8)
                    .ignoresSafeArea(edges: full ? .all : [])
                    .overlay(alignment: .topTrailing) {
                        if full {
                            RoundButton(icon: "arrow.down.right.and.arrow.up.left", label: "Restore") { model.browserFull = false }
                                .padding(12)
                        }
                    }
                if !full { list }
            } else {
                LoginsView()
            }
        }
        .background(full ? Color.black : Color.bg)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .statusBarHidden(full)
        .onChange(of: model.browserFull, initial: true) { orient(model.browserFull) }
        .onChange(of: mode) { model.browserFull = false }
        .onDisappear { model.browserFull = false }
        .task(id: model.browserTab) {
            guard let id = model.browserTab else { return }
            model.browserTab = nil
            mode = "Tabs"
            current = id
            try? await model.api?.activateTab(id)
        }
        .task(id: "\(phase == .active)-\(model.tab == "browsers")-\(mode == "Tabs")") {
            guard phase == .active, model.tab == "browsers", mode == "Tabs" else { return }
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    private var list: some View {
        let all = tabs ?? []
        let yours = all.filter(\.isYours)
        let background = all.filter { !$0.isYours }
        let selected = current ?? yours.first?.id
        return List {
            if let error {
                ErrorRow(error)
            }
            if tabs != nil && error == nil && yours.isEmpty {
                Text("No tabs").font(.inter(15)).foregroundStyle(Color.text3).plainRow(top: 16, horizontal: 20)
            }
            ForEach(yours + (showBackground ? background : [])) { t in
                row(t, on: t.id == selected).plainRow(top: 1, bottom: 1, horizontal: 8)
            }
            if !background.isEmpty {
                Button { showBackground.toggle() } label: {
                    HStack(spacing: 6) {
                        Text("\(showBackground ? "Hide" : "Show") background tabs").foregroundStyle(Color.text3)
                        Text("\(background.count)").monospacedDigit().foregroundStyle(Color.text4)
                    }
                    .font(.inter(14))
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .plainRow(top: 10, bottom: 10, horizontal: 20)
            }
        }
        .plainList()
        .padding(.top, 8)
        .refreshable { await load() }
    }

    private func row(_ t: BrowserTab, on: Bool) -> some View {
        Button { activate(t.id) } label: {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: "globe").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3).frame(width: 18, height: 22)
                VStack(alignment: .leading, spacing: 2) {
                    Text(t.title.isEmpty ? t.url : t.title).font(.inter(16, .medium))
                        .foregroundStyle(t.isYours ? Color.text1 : Color.text3).lineLimit(1)
                    Text(t.host).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(1)
                }
                Spacer(minLength: 0)
                if let h = t.holder, h.by != "hanz" { Pill(h.label ?? "Agent") }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(on ? Color.ink(0.06) : Color.clear, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(on ? .isSelected : [])
        .swipeActions {
            Button("Close", systemImage: "xmark", role: .destructive) {
                Task {
                    do {
                        try await model.api?.closeTab(t.id)
                        await load()
                    } catch {
                        if let msg = model.handleError(error) { model.show(msg) }
                    }
                }
            }
        }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            tabs = try await api.browserTabs()
            error = nil
            health.ok()
        } catch APIError.signedOut {
            model.signOut()
        } catch {
            if API.isCancellation(error) { return }
            self.error = health.failed(error) ?? self.error
        }
    }

    private func activate(_ id: String) {
        current = id
        Task {
            do { try await model.api?.activateTab(id) } catch {
                if let msg = model.handleError(error) { model.show(msg) }
            }
        }
    }

    private func newTab() {
        Task {
            do {
                guard let t = try await model.api?.openTab("") else { return }
                current = t.id
                await load()
            } catch {
                if let msg = model.handleError(error) { model.show(msg) }
            }
        }
    }

    /// Maximized, Neko turns landscape to fill the screen with the desktop.
    private func orient(_ full: Bool) {
        guard let scene = UIApplication.shared.connectedScenes.first(where: { $0 is UIWindowScene }) as? UIWindowScene else { return }
        scene.windows.first?.rootViewController?.setNeedsUpdateOfSupportedInterfaceOrientations()
        scene.requestGeometryUpdate(.iOS(interfaceOrientations: full ? .landscapeRight : .portrait))
    }
}

/// Neko's web client (github.com/m1k1o/neko): a WebRTC stream of the box's Chrome with its
/// own tabs and address bar, signed in with the server's Neko user.
private struct NekoViewer: View {
    @Environment(AppModel.self) private var model
    @State private var url: URL?
    @State private var note: String?

    var body: some View {
        ZStack {
            if let url {
                Color.black
                NekoWeb(url: url)
            } else {
                Color.bg1
                if let note {
                    Text(note).font(.inter(14)).foregroundStyle(Color.text3).multilineTextAlignment(.center).padding(20)
                }
            }
        }
        .task {
            #if DEBUG
            if Demo.on {
                note = "The browser stream only runs against the server"
                return
            }
            #endif
            guard let api = model.api else { return }
            do {
                let n = try await api.nekoLogin()
                var c = URLComponents(url: Config.api, resolvingAgainstBaseURL: false)!
                c.port = n.port
                c.path = "/"
                c.queryItems = [URLQueryItem(name: "usr", value: n.user), URLQueryItem(name: "pwd", value: n.password), URLQueryItem(name: "embed", value: "1")]
                url = c.url
            } catch {
                if let msg = model.handleError(error) {
                    note = msg
                }
            }
        }
    }
}

private struct NekoWeb: UIViewRepresentable {
    let url: URL

    func makeUIView(context: Context) -> WKWebView {
        let c = WKWebViewConfiguration()
        c.allowsInlineMediaPlayback = true
        c.mediaTypesRequiringUserActionForPlayback = []
        let w = WKWebView(frame: .zero, configuration: c)
        w.isOpaque = false
        w.backgroundColor = .black
        w.scrollView.backgroundColor = .black
        w.scrollView.isScrollEnabled = false
        w.scrollView.bounces = false
        w.scrollView.contentInsetAdjustmentBehavior = .never
        w.load(URLRequest(url: url))
        return w
    }

    func updateUIView(_ w: WKWebView, context: Context) {}
}

/// neo's own website logins: each site's session, the login running now, and the Duo
/// passcode box, so the code never goes through chat.
struct LoginsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var data: Logins?
    @State private var error: String?
    @State private var health = FetchHealth()
    @State private var shot: UIImage?
    @State private var shotAt: Double?

    var body: some View {
        List {
            if let error { ErrorRow(error) }
            if let data {
                if !data.browser {
                    Text("The browser isn't answering, so logins can't run right now.").font(.inter(15)).foregroundStyle(Color.tOrange)
                        .plainRow(top: 8, bottom: 8, horizontal: 20)
                }
                if let site = data.sites.first(where: \.waitingForCode) {
                    Passcode(site: site, live: data.live) { await load() }.plainRow(top: 6, bottom: 10, horizontal: 16)
                }
                if let live = data.live { session(live).plainRow(top: 6, bottom: 10, horizontal: 16) }
                if data.sites.isEmpty {
                    Text("No sites").font(.inter(15)).foregroundStyle(Color.text3).plainRow(top: 16, horizontal: 20)
                }
                ForEach(data.sites) { s in SiteRow(site: s) { await load() }.plainRow(top: 10, bottom: 10, horizontal: 20) }
            }
        }
        .plainList()
        .scrollDismissesKeyboard(.interactively)
        .refreshable { await load() }
        .task(id: "\(phase == .active)-\(model.tab == "browsers")") {
            guard phase == .active, model.tab == "browsers" else { return }
            while !Task.isCancelled {
                await load()
                let running = data?.live?.running == true || data?.sites.contains { $0.running != nil } == true
                try? await Task.sleep(for: .seconds(running ? 1 : 4))
            }
        }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            let d = try await api.logins()
            data = d
            model.codeWanted = d.sites.filter(\.waitingForCode).count
            error = nil
            health.ok()
            if let at = d.live?.shotAt, at != shotAt, let bytes = try? await api.loginShot() {
                shotAt = at
                shot = UIImage(data: bytes)
            }
        } catch APIError.signedOut {
            model.signOut()
        } catch {
            if API.isCancellation(error) { return }
            self.error = health.failed(error) ?? self.error
        }
    }

    private func session(_ live: LiveLogin) -> some View {
        let (word, status) = loginPhase(live.phase)
        let end = live.finishedAt ?? Date().timeIntervalSince1970
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Text(live.running ? "Logging in" : "Last login").font(.inter(15, .medium)).foregroundStyle(Color.text1)
                Pill(live.site ?? (URL(string: live.url)?.host() ?? ""))
                Spacer(minLength: 0)
            }
            HStack(spacing: 6) {
                StatusIcon(status: status, size: 13)
                Text(word).font(.inter(14)).foregroundStyle(Color.text2)
                if live.running {
                    Text("· " + seconds(end - live.startedAt)).font(.inter(14)).monospacedDigit().foregroundStyle(Color.text4)
                }
            }
            if let shot {
                Image(uiImage: shot).resizable().aspectRatio(contentMode: .fit)
                    .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 6, style: .continuous).strokeBorder(Color.line2))
                    .accessibilityLabel("The browser's login tab")
            }
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(live.steps.reversed().enumerated()), id: \.offset) { i, s in
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        Text(Date(timeIntervalSince1970: s.at).formatted(date: .omitted, time: .standard)).font(.inter(13)).monospacedDigit().foregroundStyle(Color.text4)
                        Text(s.text).font(.inter(14)).foregroundStyle(i == 0 && live.running ? Color.text1 : Color.text3)
                    }
                }
            }
            if let e = live.error { Text(e).font(.inter(13)).foregroundStyle(Color.tRed) }
        }
        .padding(12)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func seconds(_ s: Double) -> String { s < 60 ? "\(Int(s.rounded()))s" : "\(Int(s) / 60)m \(Int(s) % 60)s" }
}

private func loginPhase(_ p: String) -> (String, Status) {
    switch p {
    case "signing_in": ("Signing in", .running)
    case "duo": ("At Duo", .running)
    case "code": ("Waiting for passcode", .blocked)
    case "verifying": ("Checking passcode", .running)
    case "done": ("Signed in", .done)
    case "failed": ("Failed", .failed)
    default: ("Starting", .running)
    }
}

private struct Passcode: View {
    let site: SiteLogin
    let live: LiveLogin?
    let sent: () async -> Void
    @Environment(AppModel.self) private var model
    @State private var code = ""
    @State private var busy = false
    @State private var done = false
    @State private var error: String?
    @FocusState private var focused: Bool

    private var digits: String { code.filter(\.isNumber) }
    private var valid: Bool { (4...10).contains(digits.count) && code.allSatisfy { $0.isNumber || $0 == " " || $0 == "-" } }

    var body: some View {
        let again = done && live?.site == site.site && live?.phase == "code"
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .top, spacing: 10) {
                Image(systemName: "iphone").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text2).padding(.top, 2)
                VStack(alignment: .leading, spacing: 2) {
                    Text("Duo passcode for \(site.hosts.first ?? site.site)").font(.inter(15, .medium)).foregroundStyle(Color.text1)
                    Text(done && !again ? "Code entered. Waiting for Duo to accept it." : "Duo texted you a code\(site.running.map { " \($0.ago.lowercased())" } ?? ""). The login waits up to 4 minutes.")
                        .font(.inter(14)).foregroundStyle(Color.text3)
                }
            }
            HStack(spacing: 8) {
                TextField("", text: $code, prompt: Text("123456").foregroundStyle(Color.text4))
                    .font(.mono(18)).foregroundStyle(Color.text1)
                    .keyboardType(.numberPad)
                    .textContentType(.oneTimeCode)
                    .focused($focused)
                    .padding(.horizontal, 14)
                    .frame(height: 40)
                    .background(Color.bg2, in: Capsule())
                    .overlay(Capsule().strokeBorder(Color.line2))
                    .accessibilityLabel("Duo passcode")
                LinearButton(title: busy ? "Entering…" : "Enter code", primary: true, busy: busy || !valid, action: submit)
            }
            if let error { FormError(error) }
        }
        .padding(12)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func submit() {
        busy = true
        error = nil
        Task {
            do {
                try await model.api?.enterCode(digits)
                done = true
                code = ""
                await sent()
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
            busy = false
        }
    }
}

private struct SiteRow: View {
    let site: SiteLogin
    let changed: () async -> Void
    @Environment(AppModel.self) private var model
    @State private var busy: String?
    @State private var error: String?

    var body: some View {
        let state = sessionState
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 8) {
                StatusIcon(status: state.0, size: 14)
                Text(site.site).font(.inter(16, .medium)).foregroundStyle(Color.text1)
                Spacer(minLength: 0)
            }
            Text(site.hosts.joined(separator: ", ")).font(.inter(14)).foregroundStyle(Color.text4).lineLimit(1).padding(.leading, 22)
            Group {
                Text(state.1).foregroundStyle(Color.text3)
                if let l = site.last, !l.ok, site.running == nil { Text(l.message).foregroundStyle(Color.tRed) }
                if let p = site.pausedUntil?.date, site.running == nil {
                    Text("Automatic logins paused until \(p.formatted(date: .omitted, time: .shortened))").foregroundStyle(Color.text3)
                }
                if !site.credentials { Text("No credentials: create secrets/site-\(site.credentialsSite).json on the server").foregroundStyle(Color.tRed) }
                if let error { Text(error).foregroundStyle(Color.tRed) }
            }
            .font(.inter(14))
            .padding(.leading, 22)
            HStack(spacing: 8) {
                LinearButton(title: busy == "check" ? "Checking…" : "Check", icon: "arrow.clockwise", busy: busy != nil || site.running != nil) { run("check") }
                LinearButton(title: site.running != nil ? "Logging in…" : "Log in", icon: "person.badge.key",
                             busy: busy != nil || site.running != nil || !site.credentials) { run("login") }
            }
            .padding(.leading, 22)
            .padding(.top, 6)
        }
    }

    private var sessionState: (Status, String) {
        if site.waitingForCode { return (.blocked, "Waiting for the Duo passcode") }
        if let r = site.running { return (.running, "Logging in, started \(r.ago.lowercased())") }
        guard let s = site.session else { return (.queued, "Session not checked since neo started") }
        let when = s.at.ago.lowercased()
        if s.loggedIn { return (.done, s.how == "check" ? "Signed in, checked \(when)" : "Signed in \(when)") }
        if s.how == "expired" { return (.failed, "Session expired \(when)") }
        if s.how == "check" { return (.failed, "Signed out, checked \(when)") }
        return (.failed, "Login failed \(when)")
    }

    private func run(_ what: String) {
        busy = what
        error = nil
        Task {
            do {
                if what == "login" { try await model.api?.startLogin(site.site) } else { try await model.api?.checkLogin(site.site) }
                await changed()
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
            busy = nil
        }
    }
}
