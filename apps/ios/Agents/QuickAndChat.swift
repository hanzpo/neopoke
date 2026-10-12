import PhotosUI
import SwiftUI

struct QuickJobsView: View {
    @Environment(AppModel.self) private var model
    @State private var path: [Int] = []

    var body: some View {
        NavigationStack(path: $path) {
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
        .tabBarHiddenWhenPushed(!path.isEmpty)
    }
}

/// One channel's conversation with neo. Same conversation as its Matrix room; messages are
/// mirrored there. Laid out like Messages: tailed bubbles grouped by sender, centred
/// timestamps between bursts, a typing bubble, and a delivery line under your latest message.
struct ChatView: View {
    let channel: ChannelRef
    @Environment(AppModel.self) private var model
    @State private var chat: ChatState?

    init(channel: ChannelRef) {
        self.channel = channel
        // Opens on the messages it last showed, as Messages does, not on a blank screen.
        _chat = State(initialValue: LastSeen.load("chat.\(channel.id)"))
    }
    @State private var pending: [Outgoing] = []
    @State private var draft = ""
    @State private var atBottom = true
    @State private var position = ScrollPosition(edge: .bottom)
    /// neo's messages that arrived while you were scrolled up, shown on the jump button.
    @State private var unseen = 0
    /// Set once the first fetch has landed, so only messages that arrive afterwards pop in.
    @State private var settled = false
    /// Photos attached in the composer, waiting to go with the next message.
    @State private var photos: [Photo] = []
    @State private var viewing: Viewed?
    @State private var toast: String?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private struct Outgoing: Identifiable {
        let id = UUID()
        let text: String
        var photos: [Photo] = []
        var failed = false
        /// how many identical messages the conversation already held when this one was sent
        var seen = 0
    }

    private struct Line: Identifiable {
        let id: String
        let mine: Bool
        let text: String
        let date: Date?
        var images: [String] = []
        var outgoing: Outgoing?

        var hasPictures: Bool { !images.isEmpty || !(outgoing?.photos.isEmpty ?? true) }
    }


    /// Bursts further apart than this get their own timestamp, as in Messages.
    private static let gap: TimeInterval = 15 * 60

    private var lines: [Line] {
        let sent: [Line] = (chat?.turns ?? []).map { Line(id: "t\($0.id)", mine: $0.role == "user", text: $0.text, date: $0.ts.date, images: $0.images ?? []) }
        let sending: [Line] = pending.map { Line(id: $0.id.uuidString, mine: true, text: $0.text, date: nil, outgoing: $0) }
        return sent + sending
    }

    var body: some View {
        // Pushed from the channel list. Still not a bare scroll view: a re-tap of the Chat tab
        // jumps to the newest message (below) rather than iOS's scroll to the top.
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
            Composer(
                placeholder: channel.main ? "Message neo…" : "Message \(channel.name)…",
                text: $draft,
                tray: photos.isEmpty ? nil : AnyView(PhotoTray(photos: $photos)),
                leading: AnyView(AttachPhotos(photos: $photos, toast: $toast)),
                ready: !photos.isEmpty
            ) {
                send(Outgoing(text: $0, photos: photos))
                photos = []
            }
        }
        .overlay(alignment: .top) {
            if let toast {
                Text(toast).font(.footnote).padding(.horizontal, 12).padding(.vertical, 8)
                    .background(Color.surface3, in: Capsule()).padding(.top, 4)
                    .task { try? await Task.sleep(for: .seconds(3)); self.toast = nil }
                    .transition(.move(edge: .top).combined(with: .opacity))
            }
        }
        .animation(.snappy, value: toast)
        .fullScreenCover(item: $viewing) { PictureViewer(image: $0.image) }
        .background { Color.bg.ignoresSafeArea() }
        .navigationBarTitleDisplayMode(.inline)
        .onAppear { model.channelOnScreen = channel.id }
        .onDisappear { if model.channelOnScreen == channel.id { model.channelOnScreen = nil } }
        .toolbar {
            ToolbarItem(placement: .principal) {
                VStack(spacing: 2) {
                    ChannelAvatar(kind: channel.kind, size: 30)
                        .overlay {
                            // A ring ripples out of the avatar while neo is working on a reply.
                            if chat?.busy == true && !reduceMotion {
                                Circle().stroke(Color.accent, lineWidth: 1.5)
                                    .phaseAnimator([false, true]) { v, out in
                                        v.scaleEffect(out ? 1.45 : 1).opacity(out ? 0 : 0.9)
                                    } animation: { out in out ? .easeOut(duration: 1.3) : nil }
                                    .transition(.opacity)
                            }
                        }
                        .animation(.smooth, value: chat?.busy)
                    HStack(spacing: 2) {
                        Text(channel.name).font(.caption.weight(.medium))
                        Image(systemName: "chevron.right").font(.system(size: 8, weight: .bold)).foregroundStyle(Color.fg3)
                    }
                    .foregroundStyle(Color.fgStrong)
                }
                .accessibilityElement(children: .combine)
                .accessibilityLabel(channel.main ? "Chat with neo" : "\(channel.name) channel")
            }
        }
        .task(id: channel.id) {
            while !Task.isCancelled {
                if let api = model.api, let c = try? await api.chat(room: channel.id) {
                    let changed = chat?.turns.count != c.turns.count || chat?.turns.last?.id != c.turns.last?.id
                    chat = c
                    if changed { LastSeen.save(c, "chat.\(channel.id)") }
                    pending.removeAll { !$0.failed && Self.matches($0, in: c.turns) > $0.seen }
                    if !settled {
                        try? await Task.sleep(for: .milliseconds(400))
                        settled = true
                    }
                }
                try? await Task.sleep(for: .seconds(2.5))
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
        var out = out
        out.seen = Self.matches(out, in: chat?.turns ?? [])
        pending.append(out)
        let sent = out
        Task {
            if await model.run({ try await $0.say(sent.text, room: channel.id, images: sent.photos.map(\.data)) }) != nil,
               let i = pending.firstIndex(where: { $0.id == sent.id }) {
                pending[i].failed = true
            }
        }
    }

    private func retry(_ out: Outgoing) {
        pending.removeAll { $0.id == out.id }
        send(Outgoing(text: out.text, photos: out.photos))
    }

    /// Your turns that look like `out`: same words, same number of pictures.
    private static func matches(_ out: Outgoing, in turns: [ChatTurn]) -> Int {
        turns.filter { $0.role == "user" && $0.text == out.text && ($0.images?.count ?? 0) == out.photos.count }.count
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

    /// A message: its pictures, then its words in a bubble.
    private func bubble(_ line: Line, tail: Bool) -> some View {
        VStack(alignment: line.mine ? .trailing : .leading, spacing: 2) {
            if line.hasPictures { pictures(line) }
            if !line.text.isEmpty || !line.hasPictures { textBubble(line, tail: tail) }
        }
        .opacity(line.outgoing?.failed == false ? 0.7 : 1)
        // Your sends and neo's replies spring out of their own side, as in Messages. A sent
        // message swapping from pending to confirmed keeps still; it already popped.
        .modifier(PopIn(active: settled && (line.outgoing != nil || !line.mine), anchor: line.mine ? .bottomTrailing : .bottomLeading))
        .containerRelativeFrame(.horizontal, alignment: line.mine ? .trailing : .leading) { w, _ in w * 0.78 }
        .frame(maxWidth: .infinity, alignment: line.mine ? .trailing : .leading)
    }

    private func pictures(_ line: Line) -> some View {
        let sources: [ChatPicture.Source] = line.outgoing.map { out in out.photos.map { .local($0.image) } } ?? line.images.map { .remote($0) }
        return PictureGrid(sources: sources, alignment: line.mine ? .trailing : .leading) { viewing = Viewed(image: $0) }
    }

    private func textBubble(_ line: Line, tail: Bool) -> some View {
        let shape = Bubble(mine: line.mine, tail: tail)
        return Text(line.mine ? AttributedString(line.text) : markdown(line.text))
            .font(.body)
            .foregroundStyle(Color.white)
            .tint(line.mine ? Color.white : Color.imsgLink)
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
            .padding(line.mine ? .trailing : .leading, Bubble.tailWidth)
            .background(line.mine ? Color.imsgBlue : Color.imsgGrey, in: shape)
            .contentShape(.contextMenuPreview, shape)
            .contextMenu {
                Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = line.text }
                if let d = line.date {
                    Text(d.formatted(date: .abbreviated, time: .shortened))
                }
            }
    }
}

/// A photo picked for the next message: re-encoded so every model can read it (no HEIC, no
/// EXIF rotation) and shrunk to 2048 px, past which models downscale anyway.
struct Photo: Identifiable, Equatable {
    static let max = 4
    private static let maxSide: CGFloat = 2048
    private static let keepBytes = 2_000_000

    let id = UUID()
    let data: Data
    let image: UIImage

    init?(_ raw: Data) {
        guard let src = UIImage(data: raw) else { return nil }
        let scale = min(1, Self.maxSide / Swift.max(src.size.width, src.size.height))
        let png = raw.starts(with: [0x89, 0x50, 0x4E, 0x47])
        // A screenshot that's already small enough goes as it is, sharp.
        if png && scale == 1 && raw.count <= Self.keepBytes {
            data = raw
            image = src
            return
        }
        let size = CGSize(width: (src.size.width * scale).rounded(), height: (src.size.height * scale).rounded())
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let out = UIGraphicsImageRenderer(size: size, format: format).image { _ in src.draw(in: CGRect(origin: .zero, size: size)) }
        if png, let p = out.pngData(), p.count <= Self.keepBytes {
            data = p
        } else if let j = out.jpegData(compressionQuality: 0.85) {
            data = j
        } else {
            return nil
        }
        image = out
    }
}

/// A picture being looked at full screen.
struct Viewed: Identifiable {
    let id = UUID()
    let image: UIImage
}

/// The composer's photo button: picks from the library, up to `Photo.max` a message.
struct AttachPhotos: View {
    @Binding var photos: [Photo]
    @Binding var toast: String?
    @State private var picks: [PhotosPickerItem] = []

    var body: some View {
        PhotosPicker(selection: $picks, maxSelectionCount: max(1, Photo.max - photos.count), matching: .images) {
            Image(systemName: "plus").font(.system(size: 18, weight: .semibold)).foregroundStyle(Color.fg).frame(width: 30, height: 30)
        }
        .buttonStyle(.glass)
        .buttonBorderShape(.circle)
        .disabled(photos.count >= Photo.max)
        .accessibilityLabel("Attach photos")
        .onChange(of: picks) { _, items in
            guard !items.isEmpty else { return }
            picks = []
            Task { await attach(items) }
        }
    }

    private func attach(_ items: [PhotosPickerItem]) async {
        for item in items {
            guard photos.count < Photo.max else {
                toast = "Up to \(Photo.max) photos per message"
                break
            }
            if let data = try? await item.loadTransferable(type: Data.self), let photo = Photo(data) {
                photos.append(photo)
            } else {
                toast = "Couldn't load that photo"
            }
        }
    }
}

/// One picture on its own at its own shape; several as a grid of squares, two a row.
struct PictureGrid: View {
    let sources: [ChatPicture.Source]
    var alignment: HorizontalAlignment = .leading
    let open: (UIImage) -> Void

    var body: some View {
        if sources.count == 1 {
            ChatPicture(source: sources[0], single: true, open: open)
        } else {
            VStack(alignment: alignment, spacing: 4) {
                ForEach(0..<(sources.count + 1) / 2, id: \.self) { row in
                    HStack(spacing: 4) {
                        ForEach(row * 2..<min(row * 2 + 2, sources.count), id: \.self) { i in
                            ChatPicture(source: sources[i], single: false, open: open)
                        }
                    }
                }
            }
        }
    }
}

/// The photos waiting in the composer, each with a remove button.
struct PhotoTray: View {
    @Binding var photos: [Photo]

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 10) {
                ForEach(photos) { p in
                    Image(uiImage: p.image)
                        .resizable()
                        .scaledToFill()
                        .frame(width: 64, height: 64)
                        .clipShape(.rect(cornerRadius: 12))
                        .overlay(alignment: .topTrailing) {
                            Button { withAnimation(.snappy) { photos.removeAll { $0.id == p.id } } } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 20))
                                    .symbolRenderingMode(.palette)
                                    .foregroundStyle(Color.bg, Color.fgStrong)
                            }
                            .buttonStyle(.plain)
                            .offset(x: 6, y: -6)
                            .accessibilityLabel("Remove photo")
                        }
                        .transition(.scale(scale: 0.6).combined(with: .opacity))
                }
            }
            .padding(.top, 6)
            .padding(.trailing, 6)
            .padding(.leading, 4)
        }
    }
}

/// Fetched pictures for the app's lifetime; their bytes never change.
@MainActor enum PictureCache {
    static var images: [String: UIImage] = [:]
}

/// A picture in the conversation: one you just sent (still local) or one stored by the daemon.
struct ChatPicture: View {
    enum Source: Hashable {
        case remote(String)
        case local(UIImage)
    }

    let source: Source
    /// on its own, at its own shape; otherwise a square in a grid
    let single: Bool
    let open: (UIImage) -> Void
    @Environment(AppModel.self) private var model
    @State private var image: UIImage?
    @State private var failed = false

    var body: some View {
        Group {
            if let image {
                Button { open(image) } label: {
                    if single {
                        Image(uiImage: image).resizable().scaledToFit().frame(maxWidth: 240, maxHeight: 300)
                    } else {
                        Image(uiImage: image).resizable().scaledToFill().frame(width: 116, height: 116)
                    }
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Picture")
            } else {
                Rectangle()
                    .fill(Color.surface3)
                    .frame(width: single ? 200 : 116, height: single ? 150 : 116)
                    .overlay {
                        if failed {
                            Image(systemName: "photo").foregroundStyle(Color.fg3)
                        } else {
                            ProgressView()
                        }
                    }
                    .accessibilityLabel(failed ? "Picture unavailable" : "Loading picture")
            }
        }
        .clipShape(.rect(cornerRadius: 16))
        .task(id: source) { await load() }
    }

    private func load() async {
        switch source {
        case .local(let i):
            image = i
        case .remote(let id):
            if let cached = PictureCache.images[id] {
                image = cached
                return
            }
            guard let api = model.api, let data = try? await api.media(id), let i = UIImage(data: data) else {
                failed = true
                return
            }
            PictureCache.images[id] = i
            image = i
        }
    }
}

/// A picture full screen: pinch to look closer, share or save it from the toolbar.
struct PictureViewer: View {
    let image: UIImage
    @Environment(\.dismiss) private var dismiss
    @State private var zoom: CGFloat = 1

    var body: some View {
        NavigationStack {
            Image(uiImage: image)
                .resizable()
                .scaledToFit()
                .scaleEffect(zoom)
                .gesture(
                    MagnifyGesture()
                        .onChanged { zoom = Swift.max(1, $0.magnification) }
                        .onEnded { _ in withAnimation(.snappy) { zoom = 1 } }
                )
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background { Color.black.ignoresSafeArea() }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("Done") { dismiss() }
                    }
                    ToolbarItem(placement: .primaryAction) {
                        ShareLink(item: Image(uiImage: image), preview: SharePreview("Picture", image: Image(uiImage: image)))
                    }
                }
        }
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
                        .fill(Color(white: 0.6))
                        .frame(width: 8, height: 8)
                        .opacity(0.35 + 0.65 * phase)
                        .offset(y: -2 * phase)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .padding(.leading, Bubble.tailWidth)
        .background(Color.imsgGrey, in: Bubble(mine: false, tail: true))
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
                    .foregroundStyle(Color.white)
                    .contentTransition(.numericText(value: Double(unseen)))
                    .padding(.horizontal, 5)
                    .frame(minWidth: 18, minHeight: 18)
                    .background(Color.accent, in: Capsule())
                    .offset(x: 4, y: -4)
                    .transition(.scale(scale: 0.3).combined(with: .opacity))
            }
        }
        .animation(.bouncy(duration: 0.35), value: unseen)
        .accessibilityLabel(unseen > 0 ? "Jump to latest, \(unseen) new" : "Jump to latest")
    }
}

extension View {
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
    /// Whether the reader has scrolled by hand. Until then every layout change (the push
    /// transition resets the offset to the top, the composer arriving shrinks the view)
    /// keeps it on the newest message.
    @State private var touched = false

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
            // Content can be there from the first frame (it's cached); start on the newest
            // message then too, not at the top with the jump button showing.
            .defaultScrollAnchor(.bottom, for: .initialOffset)
            .onAppear { position.scrollTo(edge: .bottom) }
            .onScrollPhaseChange { _, phase in
                if phase == .interacting { touched = true }
            }
            .onScrollGeometryChange(for: Metrics.self) { g in
                // containerSize is already the area between the insets (bars, composer,
                // keyboard); contentOffset is measured from the top of the whole frame.
                let visible = g.containerSize.height
                return Metrics(visible: visible, content: g.contentSize.height, gap: g.contentSize.height - g.contentOffset.y - g.contentInsets.top - visible)
            } action: { old, new in
                #if DEBUG
                if UserDefaults.standard.bool(forKey: "logScroll") { print("[scroll] visible=\(Int(new.visible)) content=\(Int(new.content)) gap=\(Int(new.gap)) oldGap=\(Int(old.gap))") }
                #endif
                // Judge "pinned" by where we were before this change: a resize or a new
                // message moves the bottom away for a moment without the reader scrolling.
                let resized = old.visible != new.visible || old.content != new.content
                if !touched && new.gap > 0.5 {
                    position.scrollTo(edge: .bottom)
                    atBottom = true
                } else if resized && old.gap < 40 {
                    position.scrollTo(edge: .bottom)
                } else {
                    atBottom = new.gap < 40
                }
            }
    }
}
