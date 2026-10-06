import SwiftUI

struct QuickJobsView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        NavigationStack {
            List {
                if model.loaded && model.quick.isEmpty {
                    Text("No quick jobs yet. neo starts these for small lookups.").foregroundStyle(Color.fg3).listRowBackground(Color.clear)
                }
                ForEach(model.quick.prefix(80)) { t in
                    NavigationLink(value: t.id) {
                        VStack(alignment: .leading, spacing: 4) {
                            HStack {
                                Lozenge(status: t.status)
                                Spacer()
                                Text((t.startedAt ?? t.createdAt).ago).font(.caption).foregroundStyle(Color.fg3)
                            }
                            Text(t.heading).font(.subheadline.weight(.medium)).foregroundStyle(Color.fgStrong).lineLimit(2)
                            if let line = t.status == .running ? t.progress : (t.result ?? t.error) {
                                Text(line).font(.footnote).foregroundStyle(Color.fg2).lineLimit(2)
                            }
                        }
                        .padding(.vertical, 4)
                    }
                    .listRowBackground(Color.surface)
                    .swipeActions {
                        if t.status.finished {
                            Button("Hide") { Task { _ = await model.run { try await $0.hide(t.id, true) } } }.tint(.surface3)
                        }
                    }
                }
            }
            .scrollContentBackground(.hidden)
            .background(Color.bg)
            .navigationTitle("Quick jobs")
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            .refreshable { await model.refresh() }
            .toolbar {
                if model.quick.contains(where: { $0.status.finished }) {
                    Button("Hide finished") { Task { _ = await model.run { try await $0.hideFinished(kind: "ephemeral") } } }
                }
            }
        }
    }
}

/// Talking to neo. Same conversation as the Matrix room; messages are mirrored there.
/// Laid out like Messages: tailed bubbles grouped by sender, centred timestamps
/// between bursts, a typing bubble, and a delivery line under your latest message.
struct ChatView: View {
    @Environment(AppModel.self) private var model
    @State private var chat: ChatState?
    @State private var pending: [Outgoing] = []
    @State private var draft = ""
    @State private var atBottom = true
    /// Hidden until the first fetch has been laid out at the bottom, so opening the chat
    /// lands on the newest message instead of scrolling down to it from the top.
    @State private var ready = false
    /// neo's messages that arrived while you were scrolled up, shown on the jump button.
    @State private var unseen = 0

    private struct Outgoing: Identifiable {
        let id = UUID()
        let text: String
        var failed = false
    }

    private struct Line: Identifiable {
        let id: String
        let mine: Bool
        let text: String
        let date: Date?
        var outgoing: Outgoing?
    }

    /// Bursts further apart than this get their own timestamp, as in Messages.
    private static let gap: TimeInterval = 15 * 60

    private var lines: [Line] {
        (chat?.turns ?? []).map { Line(id: "t\($0.id)", mine: $0.role == "user", text: $0.text, date: $0.ts.date) }
            + pending.map { Line(id: $0.id.uuidString, mine: true, text: $0.text, date: nil, outgoing: $0) }
    }

    var body: some View {
        NavigationStack {
            ScrollViewReader { proxy in
                ScrollView {
                    let lines = lines
                    let typing = chat?.busy == true || pending.contains { !$0.failed }
                    let lastMine = lines.lastIndex { $0.mine }
                    // Not lazy: with only the recent messages fetched, exact heights are cheap
                    // and let the jump to the bottom land precisely.
                    VStack(spacing: 0) {
                        ForEach(Array(lines.enumerated()), id: \.element.id) { i, line in
                            let prev = i > 0 ? lines[i - 1] : nil
                            let next = i + 1 < lines.count ? lines[i + 1] : nil
                            let stamp = stampAbove(line, after: prev)
                            let startsGroup = stamp != nil || prev?.mine != line.mine
                            let endsGroup = next == nil || next?.mine != line.mine || stampAbove(next!, after: line) != nil
                            if let stamp {
                                Text(stamp)
                                    .font(.caption2.weight(.medium))
                                    .foregroundStyle(Color.fg3)
                                    .frame(maxWidth: .infinity)
                                    .padding(.top, i == 0 ? 4 : 18)
                                    .padding(.bottom, 6)
                            }
                            bubble(line, tail: endsGroup && !(line.mine == false && typing && next == nil))
                                .padding(.top, startsGroup && stamp == nil ? 10 : 2)
                            if i == lastMine, let status = delivery(line) {
                                status
                                    .frame(maxWidth: .infinity, alignment: .trailing)
                                    .padding(.trailing, 6)
                                    .padding(.top, 3)
                            }
                        }
                        if typing {
                            TypingBubble()
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.top, lines.last?.mine == false ? 2 : 10)
                                .transition(.opacity.combined(with: .scale(scale: 0.8, anchor: .bottomLeading)))
                        }
                        Color.clear.frame(height: 1).id("end")
                            // "At the bottom" means the end of the conversation is on screen.
                            // A sentinel reaching 60pt back up gives a little slack; measuring
                            // scroll offsets instead broke whenever the keyboard changed the insets.
                            .background(alignment: .bottom) {
                                Color.clear.frame(height: 60)
                                    .onScrollVisibilityChange(threshold: 0.01) { visible in
                                        atBottom = visible
                                        if visible { unseen = 0 }
                                    }
                            }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .animation(.snappy, value: typing)
                    .opacity(ready ? 1 : 0)
                }
                // Follow new messages only when already at the bottom, so reading
                // back through history isn't yanked away by a reply.
                .onChange(of: chat?.turns.count) { old, new in
                    if !ready {
                        Task { @MainActor in
                            await Task.yield()
                            proxy.scrollTo("end", anchor: .bottom)
                            ready = true
                            // Once more after the reveal, in case layout settled late.
                            try? await Task.sleep(for: .milliseconds(50))
                            proxy.scrollTo("end", anchor: .bottom)
                        }
                        return
                    }
                    if atBottom { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
                    else { unseen += max(0, (new ?? 0) - (old ?? 0)) }
                }
                .onChange(of: pending.count) { old, new in
                    if new > old { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
                }
                .onChange(of: chat?.busy) { if atBottom { withAnimation { proxy.scrollTo("end", anchor: .bottom) } } }
                .scrollDismissesKeyboard(.interactively)
                .defaultScrollAnchor(.bottom)
                .keepsBottomWithKeyboard(proxy)
                // The visible area changes under us: the keyboard comes and goes, and the tab
                // bar hides and returns with it. Stay pinned to the newest message through all
                // of that if we were there, or it ends up tucked under the composer.
                .onScrollGeometryChange(for: CGFloat.self) { $0.containerSize.height - $0.contentInsets.bottom } action: { _, _ in
                    if atBottom && ready { proxy.scrollTo("end", anchor: .bottom) }
                }
                .overlay(alignment: .bottomTrailing) {
                    if !atBottom {
                        JumpToLatest(unseen: unseen) { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
                            .padding(.trailing, 14)
                            .padding(.bottom, 8)
                            .transition(.scale(scale: 0.6).combined(with: .opacity))
                    }
                }
                .animation(.snappy(duration: 0.2), value: atBottom)
            }
            .background { Color.bg.ignoresSafeArea() }
            .safeAreaInset(edge: .bottom) {
                Composer(placeholder: "Message neo…", text: $draft) { send(Outgoing(text: $0)) }
            }
            .navigationBarTitleDisplayMode(.inline)
            .hidesTabBarWithKeyboard()
            .toolbar {
                ToolbarItem(placement: .principal) {
                    VStack(spacing: 2) {
                        Text("n")
                            .font(.system(size: 15, weight: .semibold, design: .rounded))
                            .foregroundStyle(Color.bg)
                            .frame(width: 30, height: 30)
                            .background(Color.fg2, in: Circle())
                        Text("neo").font(.caption2.weight(.medium)).foregroundStyle(Color.fgStrong)
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityLabel("Chat with neo")
                }
            }
            .task {
                while !Task.isCancelled {
                    if let api = model.api, let c = try? await api.chat() {
                        chat = c
                        let mine = c.turns.filter { $0.role == "user" }.map(\.text)
                        pending.removeAll { !$0.failed && mine.contains($0.text) }
                    } else if chat == nil {
                        ready = true // nothing to land on; don't leave the chat blank
                    }
                    try? await Task.sleep(for: .seconds(2.5))
                }
            }
        }
    }

    private func send(_ out: Outgoing) {
        pending.append(out)
        Task {
            if await model.run({ try await $0.say(out.text) }) != nil,
               let i = pending.firstIndex(where: { $0.id == out.id }) {
                pending[i].failed = true
            }
        }
    }

    private func retry(_ out: Outgoing) {
        pending.removeAll { $0.id == out.id }
        send(Outgoing(text: out.text))
    }

    private func stampAbove(_ line: Line, after prev: Line?) -> String? {
        guard let d = line.date else { return nil }
        if let p = prev?.date, d.timeIntervalSince(p) < Self.gap { return nil }
        if prev != nil && prev?.date == nil { return nil }
        let cal = Calendar.current
        let time = d.formatted(date: .omitted, time: .shortened)
        if cal.isDateInToday(d) { return "Today \(time)" }
        if cal.isDateInYesterday(d) { return "Yesterday \(time)" }
        if let week = cal.date(byAdding: .day, value: -6, to: .now), d > week {
            return "\(d.formatted(.dateTime.weekday(.wide))) \(time)"
        }
        return "\(d.formatted(.dateTime.weekday(.abbreviated).month(.abbreviated).day())) at \(time)"
    }

    @ViewBuilder
    private func delivery(_ line: Line) -> (some View)? {
        if let out = line.outgoing, out.failed {
            Button { retry(out) } label: {
                Label("Not Delivered · Tap to retry", systemImage: "exclamationmark.circle.fill")
                    .font(.caption2.weight(.medium))
                    .foregroundStyle(Color.gRed)
            }
            .buttonStyle(.plain)
        } else {
            Text(line.outgoing == nil ? "Delivered" : "Sending…")
                .font(.caption2.weight(.medium))
                .foregroundStyle(Color.fg3)
        }
    }

    private func bubble(_ line: Line, tail: Bool) -> some View {
        let shape = Bubble(mine: line.mine, tail: tail)
        return Text(line.mine ? AttributedString(line.text) : markdown(line.text))
            .font(.body)
            .foregroundStyle(line.mine ? Color.bg : Color.fgStrong)
            .tint(line.mine ? Color.bg : Color.gBlue)
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
            .padding(line.mine ? .trailing : .leading, Bubble.tailWidth)
            .background(line.mine ? Color.gOrange : Color.surface3, in: shape)
            .contentShape(.contextMenuPreview, shape)
            .contextMenu {
                Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = line.text }
                if let d = line.date {
                    Text(d.formatted(date: .abbreviated, time: .shortened))
                }
            }
            .opacity(line.outgoing?.failed == false ? 0.7 : 1)
            .containerRelativeFrame(.horizontal, alignment: line.mine ? .trailing : .leading) { w, _ in w * 0.78 }
            .frame(maxWidth: .infinity, alignment: line.mine ? .trailing : .leading)
    }
}

/// A Messages bubble: a rounded body plus, on the last bubble of a burst, a tail that
/// curls out of the bottom corner on the sender's side. Space for the tail is always
/// reserved so tailed and untailed bubbles line up.
struct Bubble: Shape {
    static let tailWidth: CGFloat = 6
    let mine: Bool
    let tail: Bool

    func path(in r: CGRect) -> Path {
        let radius: CGFloat = 18
        let edge = r.maxX - Self.tailWidth
        let body = CGRect(x: r.minX, y: r.minY, width: edge - r.minX, height: r.height)
        var path = Path(roundedRect: body, cornerRadius: min(radius, r.height / 2), style: .continuous)
        if tail {
            var t = Path()
            t.move(to: CGPoint(x: edge - 5, y: r.maxY - 15))
            t.addLine(to: CGPoint(x: edge, y: r.maxY - 15))
            t.addQuadCurve(to: CGPoint(x: r.maxX, y: r.maxY), control: CGPoint(x: edge, y: r.maxY - 3))
            t.addQuadCurve(to: CGPoint(x: edge - 13, y: r.maxY - 3), control: CGPoint(x: edge - 4, y: r.maxY + 0.5))
            t.closeSubpath()
            path = Path(path.cgPath.union(t.cgPath))
        }
        // Drawn for the right-hand side; mirror for neo's bubbles on the left.
        return mine ? path : path.applying(CGAffineTransform(a: -1, b: 0, c: 0, d: 1, tx: r.minX + r.maxX, ty: 0))
    }
}

/// neo's "…" bubble while a reply is on its way.
struct TypingBubble: View {
    var body: some View {
        TimelineView(.animation) { ctx in
            let t = ctx.date.timeIntervalSinceReferenceDate
            HStack(spacing: 4) {
                ForEach(0..<3) { i in
                    let phase = (sin((t * 2 * .pi / 1.2) - Double(i) * 0.9) + 1) / 2
                    Circle()
                        .fill(Color.fg2)
                        .frame(width: 8, height: 8)
                        .opacity(0.35 + 0.65 * phase)
                        .offset(y: -2 * phase)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .padding(.leading, Bubble.tailWidth)
        .background(Color.surface3, in: Bubble(mine: false, tail: true))
        .accessibilityLabel("neo is typing")
    }
}

/// The round "jump to latest" button, with a count of messages that arrived out of view.
struct JumpToLatest: View {
    let unseen: Int
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Image(systemName: "arrow.down")
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(Color.fgStrong)
                .frame(width: 38, height: 38)
        }
        .glassEffect(.regular.interactive(), in: .circle)
        .overlay(alignment: .topTrailing) {
            if unseen > 0 {
                Text("\(unseen)")
                    .font(.caption2.weight(.bold).monospacedDigit())
                    .foregroundStyle(Color.bg)
                    .padding(.horizontal, 5)
                    .frame(minWidth: 18, minHeight: 18)
                    .background(Color.gOrange, in: Capsule())
                    .offset(x: 4, y: -4)
            }
        }
        .accessibilityLabel(unseen > 0 ? "Jump to latest, \(unseen) new" : "Jump to latest")
    }
}

/// The tab bar sits under the translucent keyboard and shows through it; hide it while typing.
private struct HidesTabBarWithKeyboard: ViewModifier {
    @State private var typing = false

    func body(content: Content) -> some View {
        content
            .toolbarVisibility(typing ? .hidden : .visible, for: .tabBar)
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in typing = true }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in typing = false }
    }
}

extension View {
    func hidesTabBarWithKeyboard() -> some View { modifier(HidesTabBarWithKeyboard()) }

    /// Keep the newest message in view when the keyboard comes up. The bottom scroll
    /// anchor doesn't always hold while the composer is pushed up, so scroll explicitly
    /// as the keyboard starts to show and again once it has settled.
    func keepsBottomWithKeyboard(_ proxy: ScrollViewProxy) -> some View {
        onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in
            withAnimation { proxy.scrollTo("end", anchor: .bottom) }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardDidShowNotification)) { _ in
            proxy.scrollTo("end", anchor: .bottom)
        }
    }
}
