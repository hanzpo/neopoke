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
            .animation(.smooth(duration: 0.4), value: model.quick.prefix(80).map { "\($0.id)\($0.status.rawValue)" })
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
    @State private var position = ScrollPosition(edge: .bottom)
    /// neo's messages that arrived while you were scrolled up, shown on the jump button.
    @State private var unseen = 0
    /// Set once the first fetch has landed, so only messages that arrive afterwards pop in.
    @State private var settled = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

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
            // Not the tab's bare root: iOS scrolls a tab's root scroll view to the top when its
            // tab is tapped again, which in a chat means the oldest message. A re-tap jumps to
            // the newest one instead (below).
            VStack(spacing: 0) {
                messages
                .pinnedToBottom($position, atBottom: $atBottom)
                .onChange(of: chat?.turns.count) { old, new in
                    if !atBottom { unseen += max(0, (new ?? 0) - (old ?? 0)) }
                }
                .onChange(of: atBottom) { if atBottom { unseen = 0 } }
                .onChange(of: pending.count) { old, new in
                    if new > old { withAnimation { position.scrollTo(edge: .bottom) } }
                }
                .scrollDismissesKeyboard(.interactively)
                .overlay(alignment: .bottomTrailing) {
                    if !atBottom {
                        JumpToLatest(unseen: unseen) { withAnimation { position.scrollTo(edge: .bottom) } }
                            .padding(.trailing, 14)
                            .padding(.bottom, 8)
                            .transition(.scale(scale: 0.6).combined(with: .opacity))
                    }
                }
                .animation(.snappy(duration: 0.2), value: atBottom)
                .onChange(of: model.chatReselect) { withAnimation { position.scrollTo(edge: .bottom) } }
                // Stacked under the scroll view rather than floating over it in a safe-area inset: the
                // scroll view then ends exactly at the composer, so its bottom is always reachable
                // however the keyboard, tab bar and composer height change around it.
                Composer(placeholder: "Message neo…", text: $draft) { send(Outgoing(text: $0)) }
            }
            .background { Color.bg.ignoresSafeArea() }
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
                            .overlay {
                                // A ring ripples out of the avatar while neo is working on a reply.
                                if chat?.busy == true && !reduceMotion {
                                    Circle().stroke(Color.gOrange, lineWidth: 1.5)
                                        .phaseAnimator([false, true]) { v, out in
                                            v.scaleEffect(out ? 1.45 : 1).opacity(out ? 0 : 0.9)
                                        } animation: { out in out ? .easeOut(duration: 1.3) : nil }
                                        .transition(.opacity)
                                }
                            }
                            .animation(.smooth, value: chat?.busy)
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
                        if !settled {
                            try? await Task.sleep(for: .milliseconds(400))
                            settled = true
                        }
                    }
                    try? await Task.sleep(for: .seconds(2.5))
                }
            }
        }
    }

    /// The conversation itself, split out of `body` to keep it type-checkable.
    private var messages: some View {
    ScrollView {
            let lines = lines
            let typing = chat?.busy == true || pending.contains { !$0.failed }
            let lastMine = lines.lastIndex { $0.mine }
            // Not lazy: only the recent messages are fetched, and exact heights keep
            // the bottom anchor precise.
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
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .animation(.snappy, value: typing)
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
                .contentTransition(.interpolate)
                .transition(.opacity)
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
            // Your sends and neo's replies spring out of their own side, as in Messages. A sent
            // message swapping from pending to confirmed keeps still; it already popped.
            .modifier(PopIn(active: settled && (line.outgoing != nil || !line.mine), anchor: line.mine ? .bottomTrailing : .bottomLeading))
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

/// Springs a newly inserted view up from an anchor. Scale and opacity only, so layout (and
/// the chat's bottom anchoring) sees the final size straight away.
private struct PopIn: ViewModifier {
    let anchor: UnitPoint
    @State private var shown: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    init(active: Bool, anchor: UnitPoint) {
        self.anchor = anchor
        _shown = State(initialValue: !active)
    }

    func body(content: Content) -> some View {
        content
            .scaleEffect(shown || reduceMotion ? 1 : 0.6, anchor: anchor)
            .opacity(shown ? 1 : 0)
            .onAppear {
                guard !shown else { return }
                withAnimation(.bouncy(duration: 0.4, extraBounce: 0.08)) { shown = true }
            }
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
                // Nudges each time another message lands out of view.
                .symbolEffect(.bounce.down, value: unseen)
                .frame(width: 38, height: 38)
        }
        .glassEffect(.regular.interactive(), in: .circle)
        .overlay(alignment: .topTrailing) {
            if unseen > 0 {
                Text("\(unseen)")
                    .font(.caption2.weight(.bold).monospacedDigit())
                    .foregroundStyle(Color.bg)
                    .contentTransition(.numericText(value: Double(unseen)))
                    .padding(.horizontal, 5)
                    .frame(minWidth: 18, minHeight: 18)
                    .background(Color.gOrange, in: Capsule())
                    .offset(x: 4, y: -4)
                    .transition(.scale(scale: 0.3).combined(with: .opacity))
            }
        }
        .animation(.bouncy(duration: 0.35), value: unseen)
        .accessibilityLabel(unseen > 0 ? "Jump to latest, \(unseen) new" : "Jump to latest")
    }
}

/// The tab bar sits under the translucent keyboard and shows through it; hide it while typing.
private struct HidesTabBarWithKeyboard: ViewModifier {
    @State private var typing = false

    func body(content: Content) -> some View {
        content
            .toolbarVisibility(typing ? .hidden : .visible, for: .tabBar)
            // Slide the bar away alongside the keyboard rather than popping it.
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in
                withAnimation(.smooth(duration: 0.25)) { typing = true }
            }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in
                withAnimation(.smooth(duration: 0.25)) { typing = false }
            }
    }
}

extension View {
    func hidesTabBarWithKeyboard() -> some View { modifier(HidesTabBarWithKeyboard()) }

    /// Chat-style scrolling, see `PinnedToBottom`.
    func pinnedToBottom(_ position: Binding<ScrollPosition>, atBottom: Binding<Bool>) -> some View {
        modifier(PinnedToBottom(position: position, atBottom: atBottom))
    }
}

/// Chat-style scrolling: open on the newest message and stay there while messages arrive and
/// the keyboard, composer and tab bar change the visible area; leave the reader alone once
/// they've scrolled up. The system's bottom anchor does most of it. The rest goes through
/// ScrollPosition's edge scrolling, which lands at the true end of the content, above the
/// composer; ScrollViewReader.scrollTo lined the last message up behind it.
struct PinnedToBottom: ViewModifier {
    @Binding var position: ScrollPosition
    @Binding var atBottom: Bool

    private struct Metrics: Equatable {
        var visible: CGFloat
        var content: CGFloat
        /// how far the true bottom is below what's on screen
        var gap: CGFloat
    }

    func body(content: Content) -> some View {
        content
            .scrollPosition($position)
            .defaultScrollAnchor(.bottom)
            .onScrollGeometryChange(for: Metrics.self) { g in
                // containerSize is already the area between the insets (bars, composer,
                // keyboard); contentOffset is measured from the top of the whole frame.
                let visible = g.containerSize.height
                return Metrics(visible: visible, content: g.contentSize.height, gap: g.contentSize.height - g.contentOffset.y - g.contentInsets.top - visible)
            } action: { old, new in
                // Judge "pinned" by where we were before this change: a resize or a new
                // message moves the bottom away for a moment without the reader scrolling.
                let resized = old.visible != new.visible || old.content != new.content
                if resized && old.gap < 40 {
                    position.scrollTo(edge: .bottom)
                } else {
                    atBottom = new.gap < 40
                }
            }
    }
}
