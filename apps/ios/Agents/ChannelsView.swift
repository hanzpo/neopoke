import SwiftUI

/// The Chat tab: neo first, then the channels recipes post into. Each channel is its own
/// conversation with neo.
struct ChannelsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var channels: [Channel] = LastSeen.load("channels") ?? []
    @State private var loaded = LastSeen.load("channels", as: [Channel].self) != nil
    @State private var error: String?
    @State private var health = FetchHealth()

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.chatPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Chat") { EmptyView() }
                List {
                    if let error {
                        ErrorRow(error)
                    }
                    if !loaded && channels.isEmpty && error == nil {
                        HStack {
                            Spacer()
                            ProgressView()
                            Spacer()
                        }
                        .plainRow(top: 36, horizontal: 20)
                    } else if loaded && channels.isEmpty && error == nil {
                        Text("No channels yet.").font(.inter(15)).foregroundStyle(Color.text3)
                            .plainRow(top: 24, horizontal: 20)
                    }
                    ForEach(channels) { c in
                        Button { model.chatPath.append(c.ref) } label: { ChannelRow(channel: c) }
                            .buttonStyle(.plain)
                            .plainRow(top: 10, bottom: 10, horizontal: 20)
                            .swipeActions(edge: .trailing) { muteButton(c) }
                            .contextMenu { muteButton(c) }
                    }
                }
                .plainList()
                .animation(.smooth(duration: 0.3), value: channels)
                .refreshable { await load() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: ChannelRef.self) { ChatView(channel: $0) }
            // Polls only while the list is on screen and active; a pushed conversation polls itself.
            .task(id: "\(phase == .active)-\(model.tab == "chat")-\(model.chatPath.isEmpty)") {
                guard phase == .active, model.tab == "chat", model.chatPath.isEmpty else { return }
                while !Task.isCancelled {
                    await load()
                    try? await Task.sleep(for: .seconds(4))
                }
            }
            .onChange(of: model.openChannel, initial: true) { openPending() }
            .onChange(of: channels) { openPending() }
        }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            let c = try await api.channels()
            // The first fetch replaces the cached list in place; only later changes animate.
            var t = Transaction()
            t.disablesAnimations = !loaded
            withTransaction(t) { channels = c }
            LastSeen.save(c, "channels")
            loaded = true
            error = nil
            health.ok()
            await prefetch(c, api: api)
        } catch APIError.signedOut {
            model.signOut()
        } catch {
            if API.isCancellation(error) { return }
            self.error = health.failed(error) ?? self.error
        }
    }

    /// Keeps every conversation's messages cached while the list is up, so tapping into one
    /// opens on its messages, never an empty screen. Only conversations with something new.
    private func prefetch(_ list: [Channel], api: API) async {
        for c in list {
            if Task.isCancelled { return }
            let cached = LastSeen.load("chat.\(c.id)", as: ChatState.self)
            guard cached == nil || cached?.turns.last?.ts != c.last?.ts else { continue }
            if let chat = try? await api.chat(room: c.id) { LastSeen.save(chat, "chat.\(c.id)") }
        }
    }

    /// A tapped notification (or `-channel` in debug) names a channel; open it once the list
    /// knows what it is called.
    private func openPending() {
        if let room = model.openChannel, let c = channels.first(where: { $0.id == room }) {
            model.chatPath = [c.ref]
            model.openChannel = nil
        } else if let kind = model.openChannelKind, let c = channels.first(where: { $0.kind == kind }) {
            model.chatPath = [c.ref]
            model.openChannelKind = nil
            #if DEBUG
            // Simulator testing: `-popAfter 3` goes back to the list after 3s, to record the transition.
            let after = UserDefaults.standard.double(forKey: "popAfter")
            if after > 0 { Task { try? await Task.sleep(for: .seconds(after)); model.chatPath = [] } }
            #endif
        }
    }

    private func muteButton(_ c: Channel) -> some View {
        Button(c.muted ? "Unmute" : "Mute", systemImage: c.muted ? "bell" : "bell.slash") {
            Task {
                do {
                    try await model.api?.mute(c.id, !c.muted)
                    await load()
                } catch {
                    if let msg = model.handleError(error) { model.show(msg) }
                }
            }
        }
        .tint(.swipeNeutral)
    }
}

private struct ChannelRow: View {
    let channel: Channel

    private static let tagRegex = try! NSRegularExpression(pattern: #"^\[[^\]]+\]\s*"#)

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            ChannelAvatar(kind: channel.kind, size: 40)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(channel.name).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                    if channel.muted {
                        Image(systemName: "bell.slash.fill").font(.system(size: 11)).foregroundStyle(Color.text4)
                            .accessibilityLabel("Muted")
                    }
                }
                HStack(alignment: .lastTextBaseline, spacing: 12) {
                    Text(channel.busy ? "Thinking…" : preview)
                        .font(.inter(15)).foregroundStyle(Color.text3).lineLimit(2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if let d = channel.last?.ts.date {
                        Text(listStamp(d)).font(.inter(15)).foregroundStyle(Color.text4).monospacedDigit()
                    }
                }
            }
        }
        .contentShape(Rectangle())
    }

    /// The last message as plain text: markdown stripped, recipe tags and line breaks dropped.
    private var preview: String {
        guard let last = channel.last else { return "" }
        var text = String(markdown(last.text).characters)
        let range = NSRange(text.startIndex..., in: text)
        if let m = Self.tagRegex.firstMatch(in: text, range: range), let r = Range(m.range, in: text) {
            text.removeSubrange(r)
        }
        text = text.split(whereSeparator: \.isNewline).joined(separator: " ")
        return last.role == "user" ? "You: \(text)" : text
    }

    private func listStamp(_ d: Date) -> String {
        let s = max(0, Date().timeIntervalSince(d))
        if s < 60 { return "now" }
        if s < 3600 { return "\(Int(s / 60))m" }
        if s < 86400 { return "\(Int(s / 3600))h" }
        if s < 604_800 { return "\(Int(s / 86400))d" }
        return "\(Int(s / 604_800))w"
    }
}

struct ChannelAvatar: View {
    let kind: String
    var size: CGFloat = 40

    var body: some View {
        Group {
            if kind == "main" {
                NeoAvatar()
            } else {
                Image(systemName: symbol).font(.system(size: size * 0.42, weight: .medium)).foregroundStyle(color)
            }
        }
        .frame(width: size, height: size)
        .background(Color.ink(0.06), in: Circle())
        .accessibilityHidden(true)
    }

    private var symbol: String {
        switch kind {
        case "swejobs": "briefcase.fill"
        case "inbox": "tray.fill"
        case "school": "graduationcap.fill"
        case "errors": "exclamationmark.octagon.fill"
        default: "number"
        }
    }

    private var color: Color {
        switch kind {
        case "swejobs": .accent
        case "inbox": .tBlue
        case "school": .tYellow
        case "errors": .tOrange
        default: .text3
        }
    }
}
