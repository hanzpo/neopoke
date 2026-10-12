import SwiftUI

/// The Chat tab: neo first, then the channels recipes post into, laid out like the
/// conversation list in Messages. Each channel is its own conversation with neo.
struct ChannelsView: View {
    @Environment(AppModel.self) private var model
    @State private var channels: [Channel] = []
    @State private var loaded = false
    @State private var path: [ChannelRef] = []

    var body: some View {
        NavigationStack(path: $path) {
            List {
                ForEach(channels) { c in
                    NavigationLink(value: c.ref) { ChannelRow(channel: c) }
                        .listRowBackground(Color.bg)
                        .listRowSeparatorTint(Color.line)
                        .swipeActions(edge: .trailing) { muteButton(c) }
                        .contextMenu { muteButton(c) }
                }
            }
            .listStyle(.plain)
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
    }

    private func load() async {
        guard let api = model.api, let c = try? await api.channels() else { return }
        channels = c
        loaded = true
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
        HStack(alignment: .top, spacing: 12) {
            ChannelAvatar(kind: channel.kind, size: 44)
            VStack(alignment: .leading, spacing: 3) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(channel.name).font(.body.weight(.semibold)).foregroundStyle(Color.fgStrong).lineLimit(1)
                    if channel.muted {
                        Image(systemName: "bell.slash.fill").font(.caption2).foregroundStyle(Color.fg3)
                            .accessibilityLabel("Muted")
                    }
                    Spacer(minLength: 8)
                    if let d = channel.last?.ts.date {
                        Text(listStamp(d)).font(.footnote).foregroundStyle(Color.fg3)
                    }
                }
                Group {
                    if channel.busy {
                        Text("neo is typing…").foregroundStyle(Color.gOrange)
                    } else {
                        Text(preview).foregroundStyle(Color.fg2)
                    }
                }
                .font(.subheadline)
                .lineLimit(2)
                .contentTransition(.opacity)
                .animation(.smooth, value: channel.busy)
            }
        }
        .padding(.vertical, 6)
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

/// A channel's round avatar: neo's "n", or a symbol on a gruvbox colour per feed.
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
        .foregroundStyle(Color.bg)
        .frame(width: size, height: size)
        .background(color, in: Circle())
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

    private var color: Color {
        switch kind {
        case "main": .fg2
        case "swejobs": .gBlue
        case "inbox": .gYellow
        case "school": .gGreen
        case "cycle": .gPurple
        case "errors": .gRed
        default: .gPurple
        }
    }
}
