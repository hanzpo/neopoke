import SwiftUI

/// The Chat tab: neo first, then the channels recipes post into, laid out like the
/// conversation list in Messages. Each channel is its own conversation with neo.
struct ChannelsView: View {
    @Environment(AppModel.self) private var model
    // Opens on the list it last showed, like Messages, rather than filling in after a fetch.
    @State private var channels: [Channel] = LastSeen.load("channels") ?? []
    @State private var loaded = LastSeen.load("channels", as: [Channel].self) != nil
    @State private var path: [ChannelRef] = []

    var body: some View {
        NavigationStack(path: $path) {
            List {
                ForEach(channels) { c in
                    NavigationLink(value: c.ref) { ChannelRow(channel: c) }
                        // Messages puts its chevron after the time, not centred on the right.
                        .navigationLinkIndicatorVisibility(.hidden)
                        // Messages' rows: 10pt above and below a 52pt avatar, room on the left
                        // for the unread dot.
                        .listRowInsets(EdgeInsets(top: 10, leading: 24, bottom: 10, trailing: 16))
                        .alignmentGuide(.listRowSeparatorLeading) { d in d[.leading] + 64 }
                        // Rules only between conversations, none above the first or under the last.
                        .listRowSeparator(.hidden, edges: c.id == channels.first?.id ? .top : [])
                        .listRowSeparator(.hidden, edges: c.id == channels.last?.id ? .bottom : [])
                        .listRowBackground(Color.bg)
                        .listRowSeparatorTint(Color.line)
                        .swipeActions(edge: .trailing) { muteButton(c) }
                        .contextMenu { muteButton(c) }
                }
            }
            .listStyle(.plain)
            .listSectionSeparator(.hidden)
            .scrollContentBackground(.hidden)
            .background(Color.bg)
            .overlay {
                if loaded && channels.isEmpty {
                    ContentUnavailableView("No channels yet", systemImage: "bubble.left.and.bubble.right",
                                           description: Text("They show up once neo is reachable."))
                }
            }
            .animation(.smooth(duration: 0.3), value: channels)
            .navigationTitle("Chats")
            .navigationDestination(for: ChannelRef.self) { ChatView(channel: $0) }
            .refreshable { await load() }
            // Polls only while the list is on screen; a pushed conversation polls itself.
            .task {
                while !Task.isCancelled {
                    await load()
                    try? await Task.sleep(for: .seconds(4))
                }
            }
            .onChange(of: model.openChannel, initial: true) { openPending() }
            .onChange(of: channels) { openPending() }
        }
        // A conversation gets the whole screen, and the tab bar stays out from under the
        // keyboard. Decided here from the path, not by the conversation itself: hidden from
        // inside the pushed view, iOS only brought the bar back after the pop had finished,
        // so it popped in a beat after the list.
        .tabBarHiddenWhenPushed(!path.isEmpty)
    }

    private func load() async {
        guard let api = model.api, let c = try? await api.channels() else { return }
        // The first fetch replaces the cached list in place; only later changes animate.
        var t = Transaction()
        t.disablesAnimations = !loaded
        withTransaction(t) { channels = c }
        LastSeen.save(c, "channels")
        loaded = true
        await prefetch(c, api: api)
    }

    /// Keeps every conversation's messages cached while the list is up, so tapping into one
    /// opens on its messages, never an empty screen. Only conversations with something new.
    private func prefetch(_ list: [Channel], api: API) async {
        for c in list {
            let cached = LastSeen.load("chat.\(c.id)", as: ChatState.self)
            guard cached == nil || cached?.turns.last?.ts != c.last?.ts else { continue }
            if let chat = try? await api.chat(room: c.id) { LastSeen.save(chat, "chat.\(c.id)") }
        }
    }

    /// A tapped notification (or `-channel` in debug) names a channel; open it once the list
    /// knows what it is called.
    private func openPending() {
        if let room = model.openChannel, let c = channels.first(where: { $0.id == room }) {
            path = [c.ref]
            model.openChannel = nil
        } else if let kind = model.openChannelKind, let c = channels.first(where: { $0.kind == kind }) {
            path = [c.ref]
            model.openChannelKind = nil
            #if DEBUG
            // Simulator testing: `-popAfter 3` goes back to the list after 3s, to record the transition.
            let after = UserDefaults.standard.double(forKey: "popAfter")
            if after > 0 { Task { try? await Task.sleep(for: .seconds(after)); path = [] } }
            #endif
        }
    }

    private func muteButton(_ c: Channel) -> some View {
        Button(c.muted ? "Unmute" : "Mute", systemImage: c.muted ? "bell" : "bell.slash") {
            Task {
                _ = try? await model.api?.mute(c.id, !c.muted)
                await load()
            }
        }
        .tint(.surface3)
    }
}

private struct ChannelRow: View {
    let channel: Channel

    var body: some View {
        HStack(alignment: .center, spacing: 12) {
            ChannelAvatar(kind: channel.kind, size: 52)
            VStack(alignment: .leading, spacing: 1) {
                HStack(alignment: .firstTextBaseline, spacing: 4) {
                    Text(channel.name).font(.body.weight(.semibold)).foregroundStyle(Color.fgStrong).lineLimit(1)
                    if channel.muted {
                        Image(systemName: "bell.slash.fill").font(.caption2).foregroundStyle(Color.fg3)
                            .accessibilityLabel("Muted")
                    }
                    Spacer(minLength: 8)
                    if let d = channel.last?.ts.date {
                        Text(listStamp(d)).font(.subheadline).foregroundStyle(Color.fg2)
                    }
                    Image(systemName: "chevron.right").font(.subheadline.weight(.semibold)).imageScale(.small).foregroundStyle(Color.fg3)
                }
                Group {
                    if channel.busy {
                        Text("neo is typing…").foregroundStyle(Color.fg2)
                    } else {
                        Text(preview).foregroundStyle(Color.fg2)
                    }
                }
                .font(.subheadline)
                .lineLimit(2, reservesSpace: true)
                .contentTransition(.opacity)
                .animation(.smooth, value: channel.busy)
            }
        }
    }

    /// The last message as plain text: markdown stripped, recipe tags and line breaks dropped.
    private var preview: String {
        guard let last = channel.last else { return "No messages yet" }
        var text = String(markdown(last.text).characters)
        if let tag = text.range(of: #"^\[[^\]]+\]\s*"#, options: .regularExpression) { text.removeSubrange(tag) }
        text = text.split(whereSeparator: \.isNewline).joined(separator: " ")
        return last.role == "user" ? "You: \(text)" : text
    }

    /// Messages-style: a time today, "Yesterday", a weekday this week, else a date.
    private func listStamp(_ d: Date) -> String {
        let cal = Calendar.current
        if cal.isDateInToday(d) { return d.formatted(date: .omitted, time: .shortened) }
        if cal.isDateInYesterday(d) { return "Yesterday" }
        if let week = cal.date(byAdding: .day, value: -6, to: .now), d > week { return d.formatted(.dateTime.weekday(.wide)) }
        return d.formatted(.dateTime.month(.abbreviated).day())
    }
}

/// A channel's round avatar, like a contact without a photo in Messages: neo's "n" on grey,
/// or a white symbol on a soft gradient of the feed's colour.
struct ChannelAvatar: View {
    let kind: String
    var size: CGFloat = 44

    var body: some View {
        Group {
            if kind == "main" {
                Text("n").font(.system(size: size * 0.5, weight: .semibold, design: .rounded))
            } else {
                Image(systemName: symbol).font(.system(size: size * 0.42, weight: .semibold))
            }
        }
        .foregroundStyle(Color.white)
        .frame(width: size, height: size)
        .background(LinearGradient(colors: colors, startPoint: .top, endPoint: .bottom), in: Circle())
        .accessibilityHidden(true)
    }

    private var symbol: String {
        switch kind {
        case "swejobs": "briefcase.fill"
        case "inbox": "tray.fill"
        case "school": "graduationcap.fill"
        case "cycle": "heart.fill"
        case "errors": "exclamationmark.octagon.fill"
        default: "number"
        }
    }

    private var colors: [Color] {
        switch kind {
        case "swejobs": [Color(hex: 0x7D7AFF), Color(hex: 0x5856D6)]
        case "inbox": [Color(hex: 0x5AC8FA), Color(hex: 0x0A84FF)]
        case "school": [Color(hex: 0xFFB340), Color(hex: 0xFF9500)]
        case "cycle": [Color(hex: 0xFF6B8A), Color(hex: 0xFF2D55)]
        case "errors": [Color(hex: 0xFF6961), Color(hex: 0xFF3B30)]
        default: [Color(hex: 0xA5ABB8), Color(hex: 0x858994)]
        }
    }
}
