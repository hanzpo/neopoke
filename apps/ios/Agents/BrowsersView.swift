import SwiftUI
import UniformTypeIdentifiers

/// The box's Chrome: every tab agents have open, live, any of which Hanz can take over;
/// and the sites neo logs itself into.
struct BrowsersView: View {
    @Environment(AppModel.self) private var model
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

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.browsersPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Browsers") {
                    if mode == "Tabs" { RoundButton(icon: "plus", label: "New tab") { newTab() } }
                }
                FilterPills(items: ["Tabs", "Site logins"], selection: $mode)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
                if mode == "Tabs" { list } else { LoginsView() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: String.self) { id in
                TabViewer(id: id, tab: tabs?.first { $0.id == id }) { await load() }
            }
        }
        .task {
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    private var list: some View {
        List {
            if let error {
                Text(error).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(top: 8, horizontal: 20)
            }
            ForEach(tabs ?? []) { t in
                Button { model.browsersPath.append(t.id) } label: {
                    HStack(alignment: .top, spacing: 12) {
                        Image(systemName: "globe").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3).frame(width: 18, height: 22)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(t.title.isEmpty ? t.url : t.title).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                            Text(t.host).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(1)
                        }
                        Spacer(minLength: 0)
                        if let h = t.holder { Pill(t.mine ? "You" : (h.label ?? "Agent")) }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .plainRow(top: 10, bottom: 10, horizontal: 20)
                .swipeActions {
                    Button("Close", systemImage: "xmark", role: .destructive) {
                        Task {
                            try? await model.api?.closeTab(t.id)
                            await load()
                        }
                    }
                }
            }
            if tabs?.isEmpty == true {
                Text("No tabs open").font(.inter(15)).foregroundStyle(Color.text3).plainRow(top: 24, horizontal: 20)
            }
        }
        .plainList()
        .refreshable { await load() }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            tabs = try await api.browserTabs()
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func newTab() {
        Task {
            do {
                guard let t = try await model.api?.openTab("") else { return }
                await load()
                model.browsersPath.append(t.id)
            } catch {
                model.show(error.localizedDescription)
            }
        }
    }
}

/// One tab's live socket: frames and page events in, input out.
@MainActor
final class LiveTab {
    private var task: URLSessionWebSocketTask?
    #if DEBUG
    private var demo: ((String) -> Void)?
    #endif

    /// Reads messages until the socket closes; throws when it drops.
    func run(id: String, token: String, opened: () -> Void, on: @escaping (TabMessage) -> Void) async throws {
        #if DEBUG
        if Demo.on {
            demo = { text in Demo.liveInput(id, text, reply: on) }
            opened()
            while true { try await Task.sleep(for: .seconds(3600)) }
        }
        #endif
        var c = URLComponents(url: URL(string: "api/browser/tabs/\(API.escape(id))/ws", relativeTo: Config.api)!.absoluteURL, resolvingAgainstBaseURL: false)!
        c.scheme = c.scheme == "http" ? "ws" : "wss"
        let t = URLSession.shared.webSocketTask(with: c.url!, protocols: ["bearer", token])
        t.maximumMessageSize = 16 << 20
        task = t
        t.resume()
        defer { t.cancel(with: .goingAway, reason: nil) }
        var first = true
        while !Task.isCancelled {
            let m = try await t.receive()
            if first {
                first = false
                opened()
            }
            let data: Data? = switch m {
            case .string(let s): Data(s.utf8)
            case .data(let d): d
            @unknown default: nil
            }
            if let data, let msg = try? JSONDecoder().decode(TabMessage.self, from: data) { on(msg) }
        }
    }

    /// Sends once the socket is up; the server reports when the page isn't reachable.
    func send(_ m: [String: Any]) {
        guard let d = try? JSONSerialization.data(withJSONObject: m), let s = String(data: d, encoding: .utf8) else { return }
        #if DEBUG
        if let demo { return demo(s) }
        #endif
        task?.send(.string(s)) { _ in }
    }

    func close() { task?.cancel(with: .goingAway, reason: nil) }
}

/// Calls `tick` once per display frame while running, to coalesce scrolls.
final class FramePump: NSObject {
    private var link: CADisplayLink?
    var tick: () -> Void = {}

    func start() {
        guard link == nil else { return }
        let l = CADisplayLink(target: self, selector: #selector(fire))
        l.add(to: .main, forMode: .common)
        link = l
    }

    func stop() {
        link?.invalidate()
        link = nil
    }

    @objc private func fire() { tick() }
}

private let keyCodes = ["Backspace": 8, "Tab": 9, "Enter": 13, "Escape": 27, "ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40]

/// One tab, live over a WebSocket: its screen as frames come in; taps, drags and typing go back.
struct TabViewer: View {
    let id: String
    let tab: BrowserTab?
    let changed: () async -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.displayScale) private var scale
    @State private var live = LiveTab()
    @State private var pump = FramePump()
    @State private var frame: (image: UIImage, w: Double, h: Double)?
    @State private var url = ""
    @State private var canBack = false
    @State private var canForward = false
    @State private var loading = false
    @State private var connected = false
    @State private var everConnected = false
    @State private var gone = false
    @State private var error: String?
    @State private var dialog: TabMessage?
    @State private var answer = ""
    @State private var wantsFiles: Bool?
    @State private var typing: Bool = {
        #if DEBUG
        // Simulator testing: `-tabKeyboard YES` brings up the typing bar.
        return UserDefaults.standard.bool(forKey: "tabKeyboard")
        #else
        return false
        #endif
    }()
    @State private var buffer = " "
    @State private var viewport: CGSize = .zero
    @State private var shown: CGSize = .zero
    @State private var scrolling = false
    @State private var dragged: CGSize = .zero
    @State private var wheel: (x: Double, y: Double, dx: Double, dy: Double)?
    @FocusState private var urlFocused: Bool
    @FocusState private var keysFocused: Bool

    var body: some View {
        VStack(spacing: 0) {
            PageHeader(title: tab?.title.isEmpty == false ? tab?.title : tab?.host) {
                HeaderButtons {
                    Button { typing.toggle() } label: { HeaderIcon(name: typing ? "keyboard.chevron.compact.down" : "keyboard") }
                        .accessibilityLabel(typing ? "Hide keyboard" : "Type")
                    Menu {
                        if tab?.mine == true {
                            Button("Hand back", systemImage: "arrow.uturn.backward") { handBack() }
                        }
                        Button("Close tab", systemImage: "xmark", role: .destructive) { close() }
                    } label: { HeaderIcon(name: "ellipsis") }
                    .accessibilityLabel("More")
                }
            }
            bar
            status
            surface
            if typing { keys }
        }
        .background { Color.bg.ignoresSafeArea() }
        .toolbar(.hidden, for: .navigationBar)
        .onAppear { url = tab?.url ?? "" }
        .onChange(of: typing) { keysFocused = typing }
        .task(id: viewport) {
            try? await Task.sleep(for: .milliseconds(150))
            if !Task.isCancelled { sendView() }
        }
        .task(id: id) { await connect() }
        .onDisappear {
            pump.stop()
            live.close()
        }
        .alert(dialog?.message ?? "", isPresented: Binding(get: { dialog != nil }, set: { if !$0 { dialog = nil } })) {
            if dialog?.type == "prompt" { TextField("", text: $answer) }
            Button("OK") { live.send(["t": "dialog", "accept": true, "text": answer]) }
            if dialog?.type != "alert" {
                Button("Cancel", role: .cancel) { live.send(["t": "dialog", "accept": false]) }
            }
        }
        .fileImporter(isPresented: Binding(get: { wantsFiles != nil }, set: { if !$0 { wantsFiles = nil } }),
                      allowedContentTypes: [.item], allowsMultipleSelection: wantsFiles == true) { result in
            guard case .success(let urls) = result, !urls.isEmpty else { return }
            let files: [[String: Any]] = urls.compactMap { u in
                let scoped = u.startAccessingSecurityScopedResource()
                defer { if scoped { u.stopAccessingSecurityScopedResource() } }
                guard let d = try? Data(contentsOf: u) else { return nil }
                return ["name": u.lastPathComponent, "data": d.base64EncodedString()]
            }
            live.send(["t": "files", "files": files])
        }
        #if DEBUG
        .task {
            // Simulator testing: `-demoTap 0.25,0.5` taps that point of the picture, as fractions;
            // `-demoScroll YES` drags up the page for a moment.
            try? await Task.sleep(for: .seconds(1.5))
            if let t = UserDefaults.standard.string(forKey: "demoTap") {
                let xy = t.split(separator: ",").compactMap { Double($0) }
                if xy.count == 2, let f = frame { click(map(CGPoint(x: xy[0] * shown.width, y: xy[1] * shown.height), f)) }
            }
            if UserDefaults.standard.bool(forKey: "demoScroll"), let f = frame {
                for i in 1...10 {
                    scroll(to: CGSize(width: 0, height: -Double(i) * 12), at: CGPoint(x: shown.width / 2, y: shown.height / 2), f)
                    try? await Task.sleep(for: .milliseconds(16))
                }
                endScroll()
            }
        }
        #endif
    }

    private var bar: some View {
        HStack(spacing: 4) {
            HeadAction(icon: "chevron.left", label: "Back") { live.send(["t": "back"]) }
                .disabled(!canBack).opacity(canBack ? 1 : 0.35)
            HeadAction(icon: "chevron.right", label: "Forward") { live.send(["t": "forward"]) }
                .disabled(!canForward).opacity(canForward ? 1 : 0.35)
            HeadAction(icon: loading ? "xmark" : "arrow.clockwise", label: loading ? "Stop" : "Reload") { live.send(["t": loading ? "stop" : "reload"]) }
            TextField("", text: $url, prompt: Text("Search or enter address").foregroundStyle(Color.text4))
                .font(.inter(15)).foregroundStyle(Color.text1)
                .keyboardType(.URL)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.go)
                .focused($urlFocused)
                .onSubmit {
                    var u = url.trimmingCharacters(in: .whitespaces)
                    if !u.contains("://") && !u.isEmpty { u = "https://" + u }
                    live.send(["t": "nav", "url": u])
                }
                .padding(.horizontal, 12)
                .frame(height: 36)
                .background(Color.bg2, in: Capsule())
                .overlay(Capsule().strokeBorder(Color.line2))
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 10)
    }

    @ViewBuilder private var status: some View {
        if let tab, let h = tab.holder {
            HStack(spacing: 10) {
                Text(tab.mine ? "You have this tab" : "\(h.label ?? "An agent is using this tab"). Tap to take over.")
                    .font(.inter(14)).foregroundStyle(Color.text3).lineLimit(2)
                Spacer(minLength: 0)
                if tab.mine {
                    Button("Hand back") { handBack() }.buttonStyle(.plain).font(.inter(14, .medium)).foregroundStyle(Color.text1)
                }
            }
            .padding(.horizontal, 20)
            .padding(.bottom, 8)
        }
        if everConnected && !connected && !gone {
            Text("Reconnecting…").font(.inter(13)).foregroundStyle(Color.text4).padding(.horizontal, 20).padding(.bottom, 6)
        }
        if let error { Text(error).font(.inter(13)).foregroundStyle(Color.tRed).padding(.horizontal, 20).padding(.bottom, 6) }
    }

    private var surface: some View {
        GeometryReader { g in
            Group {
                if gone {
                    Text("This tab was closed").font(.inter(15)).foregroundStyle(Color.text3)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let f = frame {
                    Image(uiImage: f.image)
                        .resizable()
                        .aspectRatio(contentMode: .fit)
                        .onGeometryChange(for: CGSize.self) { $0.size } action: { shown = $0 }
                        .gesture(pointer(f))
                        .frame(width: g.size.width, height: g.size.height, alignment: .top)
                } else {
                    RoundedRectangle(cornerRadius: 6, style: .continuous).fill(Color.bg2)
                }
            }
            .onAppear { viewport = g.size }
            .onChange(of: g.size) { viewport = g.size }
        }
        .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        .padding(.horizontal, 8)
    }

    /// A tap clicks where it lands; a drag scrolls the page under it, one wheel event per frame.
    private func pointer(_ f: (image: UIImage, w: Double, h: Double)) -> some Gesture {
        DragGesture(minimumDistance: 0)
            .onChanged { v in
                if !scrolling && hypot(v.translation.width, v.translation.height) < 8 { return }
                scroll(to: v.translation, at: v.location, f)
            }
            .onEnded { v in
                if scrolling { return endScroll() }
                click(map(v.location, f))
            }
    }

    private func scroll(to translation: CGSize, at location: CGPoint, _ f: (image: UIImage, w: Double, h: Double)) {
        if !scrolling {
            scrolling = true
            pump.tick = { flushWheel() }
            pump.start()
        }
        let sx = f.w / max(shown.width, 1), sy = f.h / max(shown.height, 1)
        let p = map(location, f)
        var w = wheel ?? (p.x, p.y, 0, 0)
        w.dx -= (translation.width - dragged.width) * sx
        w.dy -= (translation.height - dragged.height) * sy
        w.x = p.x
        w.y = p.y
        wheel = w
        dragged = translation
    }

    private func flushWheel() {
        guard let w = wheel, w.dx != 0 || w.dy != 0 else { return }
        live.send(["t": "mouse", "type": "wheel", "x": w.x, "y": w.y, "dx": w.dx, "dy": w.dy])
        wheel = (w.x, w.y, 0, 0)
    }

    private func endScroll() {
        flushWheel()
        pump.stop()
        scrolling = false
        dragged = .zero
        wheel = nil
    }

    private func click(_ p: CGPoint) {
        if typing { keysFocused = true }
        live.send(["t": "mouse", "type": "down", "x": p.x, "y": p.y, "button": "left", "clicks": 1])
        live.send(["t": "mouse", "type": "up", "x": p.x, "y": p.y, "button": "left", "clicks": 1])
    }

    /// A point on the picture as page CSS pixels.
    private func map(_ p: CGPoint, _ f: (image: UIImage, w: Double, h: Double)) -> CGPoint {
        CGPoint(x: p.x / max(shown.width, 1) * f.w, y: p.y / max(shown.height, 1) * f.h)
    }

    private var keys: some View {
        VStack(spacing: 8) {
            TextField("", text: $buffer)
                .font(.inter(16)).foregroundStyle(Color.text1)
                .overlay(alignment: .leading) {
                    if buffer == " " {
                        Text("Type into the page").font(.inter(16)).foregroundStyle(Color.text4).padding(.leading, 6).allowsHitTesting(false)
                    }
                }
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .focused($keysFocused)
                .submitLabel(.return)
                .onSubmit {
                    key("Enter")
                    keysFocused = true
                }
                .onChange(of: buffer) { old, new in typed(old, new) }
                .padding(.horizontal, 14)
                .frame(height: 40)
                .background(Color.bg2, in: Capsule())
                .overlay(Capsule().strokeBorder(Color.line2))
            HStack(spacing: 6) {
                ForEach([("Tab", "Tab"), ("arrow.left", "ArrowLeft"), ("arrow.up", "ArrowUp"), ("arrow.down", "ArrowDown"), ("arrow.right", "ArrowRight"), ("delete.left", "Backspace")], id: \.1) { label, k in
                    Button { key(k) } label: {
                        Group {
                            if label == "Tab" { Text("Tab").font(.inter(14, .medium)) } else { Image(systemName: label).font(.system(size: 13, weight: .semibold)) }
                        }
                        .foregroundStyle(Color.text1)
                        .frame(maxWidth: .infinity)
                        .frame(height: 36)
                        .background(Color.pop, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color.line2))
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(k)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
    }

    /// The field always holds one space, so a delete on an empty line still shows up as a change.
    private func typed(_ old: String, _ new: String) {
        guard new != " " else { return }
        if new.count < old.count {
            for _ in 0..<(old.count - new.count) { key("Backspace") }
        } else if new.hasPrefix(old) {
            live.send(["t": "text", "text": String(new.dropFirst(old.count))])
        } else {
            live.send(["t": "text", "text": new.trimmingCharacters(in: .whitespaces)])
        }
        buffer = " "
    }

    private func key(_ k: String) {
        let code = keyCodes[k] ?? 0
        live.send(["t": "key", "type": "down", "key": k, "code": k, "keyCode": code, "text": k == "Enter" ? "\r" : ""])
        live.send(["t": "key", "type": "up", "key": k, "code": k, "keyCode": code, "text": ""])
    }

    private func sendView() {
        guard connected, viewport.width > 0, viewport.height > 0 else { return }
        live.send(["t": "view", "w": Int(viewport.width), "h": Int(viewport.height), "dpr": min(2, scale)])
    }

    private func handBack() {
        Task {
            try? await model.api?.releaseTab(id)
            await changed()
        }
    }

    private func close() {
        Task {
            try? await model.api?.closeTab(id)
            await changed()
            dismiss()
        }
    }

    private func receive(_ m: TabMessage) {
        switch m.t {
        case "frame":
            if let d = m.data.flatMap({ Data(base64Encoded: $0) }), let img = UIImage(data: d) {
                frame = (img, m.w ?? Double(img.size.width), m.h ?? Double(img.size.height))
            }
        case "nav":
            if let u = m.url, !urlFocused { url = u }
            canBack = m.back ?? false
            canForward = m.forward ?? false
        case "loading": loading = m.on ?? false
        case "dialog":
            answer = m.default ?? ""
            dialog = m
        case "files": wantsFiles = m.multiple ?? false
        case "copied":
            if let t = m.text {
                UIPasteboard.general.string = t
                model.show("Copied")
            }
        case "error": error = m.error
        case "gone": gone = true
        default: break
        }
    }

    private func connect() async {
        var wait = 0.5
        while !Task.isCancelled && !gone, let token = model.token {
            do {
                try await live.run(id: id, token: token, opened: {
                    connected = true
                    everConnected = true
                    error = nil
                    wait = 0.5
                    sendView()
                }, on: receive)
            } catch {}
            connected = false
            if Task.isCancelled || gone { return }
            try? await Task.sleep(for: .seconds(wait))
            wait = min(wait * 2, 8)
        }
    }
}

/// neo's own website logins: each site's session, the login running now, and the Duo
/// passcode box, so the code never goes through chat.
struct LoginsView: View {
    @Environment(AppModel.self) private var model
    @State private var data: Logins?
    @State private var error: String?
    @State private var shot: UIImage?
    @State private var shotAt: Double?

    var body: some View {
        List {
            if let error { Text(error).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(top: 8, horizontal: 20) }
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
        .task {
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
            if let at = d.live?.shotAt, at != shotAt, let bytes = try? await api.loginShot() {
                shotAt = at
                shot = UIImage(data: bytes)
            }
        } catch {
            self.error = error.localizedDescription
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
            if let error { Text(error).font(.inter(13)).foregroundStyle(Color.tRed) }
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
                self.error = error.localizedDescription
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
                self.error = error.localizedDescription
            }
            busy = nil
        }
    }
}
