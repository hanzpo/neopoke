import PhotosUI
import SwiftUI

/// One task as a Linear list row: its status, title, latest line and age.
struct TaskRow: View {
    let task: AgentTask
    var line: String? = nil

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            StatusIcon(status: task.status, size: 18).padding(.top, 2)
            VStack(alignment: .leading, spacing: 2) {
                Text(task.heading).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                HStack(alignment: .lastTextBaseline, spacing: 12) {
                    Text(latest ?? task.status.word)
                        .font(.inter(15)).foregroundStyle(task.status == .failed ? Color.tRed : Color.text3).lineLimit(2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Text((task.startedAt ?? task.createdAt).ago).font(.inter(15)).foregroundStyle(Color.text4).monospacedDigit()
                }
            }
        }
        .contentShape(Rectangle())
    }

    private var latest: String? {
        switch task.status {
        case .running: line ?? task.progress
        case .blocked: task.question
        default: task.result ?? task.error
        }
    }
}

/// One channel's conversation with neo. Same conversation as its Matrix room; messages are
/// mirrored there.
struct ChatView: View {
    let channel: ChannelRef
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var chat: ChatState?

    init(channel: ChannelRef) {
        self.channel = channel
        _chat = State(initialValue: LastSeen.load("chat.\(channel.id)"))
    }
    @State private var pending: [Outgoing] = []
    @State private var draft = ""
    @State private var atBottom = true
    @State private var position = ScrollPosition(edge: .bottom)
    /// neo's messages that arrived while you were scrolled up, shown on the jump button.
    @State private var unseen = 0
    /// Photos attached in the composer, waiting to go with the next message.
    @State private var photos: [Photo] = []
    @State private var viewing: Viewed?
    @State private var toast: String?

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
        var who = "user"
        let text: String
        let date: Date?
        var images: [String] = []
        var outgoing: Outgoing?

        var hasPictures: Bool { !images.isEmpty || !(outgoing?.photos.isEmpty ?? true) }
    }

    /// Bursts further apart than this get their own timestamp.
    private static let gap: TimeInterval = 15 * 60

    private var lines: [Line] {
        let sent: [Line] = (chat?.turns ?? []).map { Line(id: "t\($0.id)", mine: $0.role == "user", who: $0.role, text: $0.text, date: $0.ts.date, images: $0.images ?? []) }
        let sending: [Line] = pending.map { Line(id: $0.id.uuidString, mine: true, text: $0.text, date: nil, outgoing: $0) }
        return sent + sending
    }

    var body: some View {
        VStack(spacing: 0) {
            PageHeader(title: channel.name) { EmptyView() }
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
                        .padding(.trailing, 16)
                        .padding(.bottom, 8)
                        .transition(.opacity)
                }
            }
            .animation(.snappy(duration: 0.2), value: atBottom)
            .onChange(of: model.chatReselect) { withAnimation { position.scrollTo(edge: .bottom) } }
            // Stacked under the scroll view rather than floating over it in a safe-area inset: the
            // scroll view then ends exactly at the composer, so its bottom is always reachable
            // however the keyboard and composer height change around it.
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
        .toast($toast)
        .fullScreenCover(item: $viewing) { PictureViewer(image: $0.image) }
        .background { Color.bg.ignoresSafeArea() }
        .toolbar(.hidden, for: .navigationBar)
        .onAppear { model.channelOnScreen = channel.id }
        .onDisappear { if model.channelOnScreen == channel.id { model.channelOnScreen = nil } }
        .task(id: "\(channel.id)-\(phase == .active)-\(model.tab == "chat")") {
            guard phase == .active, model.tab == "chat" else { return }
            while !Task.isCancelled {
                if let api = model.api {
                    do {
                        let c = try await api.chat(room: channel.id)
                        let changed = chat?.turns.count != c.turns.count || chat?.turns.last?.id != c.turns.last?.id
                        chat = c
                        if changed { LastSeen.save(c, "chat.\(channel.id)") }
                        pending.removeAll { !$0.failed && Self.matches($0, in: c.turns) > $0.seen }
                    } catch {
                        model.handleError(error)
                    }
                }
                try? await Task.sleep(for: .seconds(2.5))
            }
        }
    }

    private var messages: some View {
        ScrollView {
            let lines = lines
            let thinking = chat?.busy == true || pending.contains { !$0.failed }
            // Not lazy: only the recent messages are fetched, and exact heights keep
            // the bottom anchor precise.
            VStack(alignment: .leading, spacing: 0) {
                ForEach(Array(lines.enumerated()), id: \.element.id) { i, line in
                    let prev = i > 0 ? lines[i - 1] : nil
                    let stamp = stampAbove(line, after: prev)
                    if let stamp {
                        Text(stamp)
                            .font(.inter(12))
                            .foregroundStyle(Color.text4)
                            .frame(maxWidth: .infinity)
                            .padding(.top, i == 0 ? 4 : 24)
                    }
                    let gap: CGFloat = stamp != nil ? 10 : prev?.mine != line.mine ? 18 : 8
                    if !line.mine && (prev == nil || prev?.who != line.who || stamp != nil) {
                        author(line)
                            .padding(.top, stamp != nil ? 10 : prev == nil ? 0 : 18)
                        message(line).padding(.top, 6)
                    } else {
                        message(line).padding(.top, gap)
                    }
                    if let out = line.outgoing, out.failed {
                        Button { retry(out) } label: {
                            Text("Not sent. Tap to retry").font(.inter(12, .medium)).foregroundStyle(Color.tRed)
                        }
                        .buttonStyle(.plain)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                        .padding(.top, 6)
                    }
                }
                if thinking {
                    Text("Thinking…")
                        .font(.inter(15, .medium))
                        .foregroundStyle(Color.text3)
                        .padding(.leading, MessageText.inset)
                        .padding(.top, 18)
                        .transition(.opacity)
                        .accessibilityLabel("neo is thinking")
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 16)
            .padding(.top, 4)
            .padding(.bottom, 16)
            .animation(.snappy, value: thinking)
        }
    }

    private func send(_ out: Outgoing) {
        var out = out
        out.seen = Self.matches(out, in: chat?.turns ?? [])
        pending.append(out)
        let sent = out
        Task {
            if await model.run(refreshTasks: false, { try await $0.say(sent.text, room: channel.id, images: sent.photos.map(\.data)) }) != nil,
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
        if cal.isDateInToday(d) { return "Today, \(time)" }
        if cal.isDateInYesterday(d) { return "Yesterday, \(time)" }
        if let week = cal.date(byAdding: .day, value: -6, to: .now), d > week {
            return "\(d.formatted(.dateTime.weekday(.wide))), \(time)"
        }
        return "\(d.formatted(.dateTime.weekday(.abbreviated).month(.abbreviated).day())), \(time)"
    }

    @ViewBuilder private func author(_ line: Line) -> some View {
        if line.who == "system" && !channel.main {
            Who(name: channel.name, time: line.date) { ChannelAvatar(kind: channel.kind, size: 20) }
        } else {
            Who(name: "neo", time: line.date) { NeoAvatar() }
        }
    }

    private func message(_ line: Line) -> some View {
        VStack(alignment: line.mine ? .trailing : .leading, spacing: 6) {
            if line.hasPictures { pictures(line).padding(.leading, line.mine ? 0 : MessageText.inset) }
            if !line.text.isEmpty || !line.hasPictures {
                MessageText(text: line.text, mine: line.mine)
                    .contextMenu {
                        Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = line.text }
                        if let d = line.date {
                            Text(d.formatted(date: .abbreviated, time: .shortened))
                        }
                    }
            }
        }
        .opacity(line.outgoing?.failed == false ? 0.6 : 1)
        .padding(.leading, line.mine ? 40 : 0)
        .frame(maxWidth: .infinity, alignment: line.mine ? .trailing : .leading)
    }

    private func pictures(_ line: Line) -> some View {
        let sources: [ChatPicture.Source] = line.outgoing.map { out in out.photos.map { .local($0.image) } } ?? line.images.map { .remote($0) }
        return PictureGrid(sources: sources, alignment: line.mine ? .trailing : .leading) { viewing = Viewed(image: $0) }
    }
}

/// Who wrote a run of replies, as at the top of a Linear comment: avatar, name and time.
struct Who<Avatar: View>: View {
    let name: String
    let time: Date?
    @ViewBuilder var avatar: Avatar

    var body: some View {
        HStack(spacing: 8) {
            avatar.frame(width: 20, height: 20).clipShape(Circle())
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(name).font(.inter(14, .medium)).foregroundStyle(Color.text1)
                if let time {
                    Text(time.formatted(date: .omitted, time: .shortened)).font(.inter(13)).foregroundStyle(Color.text4).monospacedDigit()
                }
            }
        }
        .accessibilityElement(children: .combine)
    }
}

struct NeoAvatar: View {
    var body: some View { Image("Mark").resizable().scaledToFill().clipShape(Circle()) }
}

/// An agent's avatar: the first letter of its name.
struct InitialAvatar: View {
    let name: String
    var body: some View {
        Text(String(name.prefix(1))).font(.inter(10, .semibold)).foregroundStyle(Color.text2)
            .frame(width: 20, height: 20)
            .background(Color.ink(0.1), in: Circle())
    }
}

/// Your message in a box; the other side's reply as plain text under its author, from the avatar's left edge.
struct MessageText: View {
    let text: String
    let mine: Bool
    var size: CGFloat = 16

    /// where the other side's text starts: past the 20pt avatar and its 8pt gap
    static let inset: CGFloat = 0

    var body: some View {
        if mine {
            Text(text)
                .font(.inter(size))
                .foregroundStyle(Color.text1)
                .lineSpacing(3)
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(Color.bg3, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(Color.line2))
                .contentShape(.contextMenuPreview, RoundedRectangle(cornerRadius: 16, style: .continuous))
        } else {
            Text(markdown(text, size: size))
                .font(.inter(size))
                .foregroundStyle(Color.text2)
                .tint(Color.link)
                .lineSpacing(3)
                .padding(.leading, Self.inset)
                .padding(.trailing, 12)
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

/// The composer's attach button: picks from the library, up to `Photo.max` a message.
struct AttachPhotos: View {
    @Binding var photos: [Photo]
    @Binding var toast: String?
    @State private var picks: [PhotosPickerItem] = []

    var body: some View {
        PhotosPicker(selection: $picks, maxSelectionCount: max(1, Photo.max - photos.count), matching: .images) {
            Image(systemName: "paperclip").font(.system(size: 17, weight: .medium)).foregroundStyle(Color.text2)
                .frame(width: 28, height: 28)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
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
                                    .foregroundStyle(Color.bg, Color.text1)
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
        }
    }
}

/// Fetched pictures held in an NSCache so iOS can evict them under memory pressure.
@MainActor enum PictureCache {
    private static let cache: NSCache<NSString, UIImage> = {
        let c = NSCache<NSString, UIImage>()
        c.countLimit = 60
        c.totalCostLimit = 64 * 1024 * 1024
        return c
    }()

    static func image(for id: String) -> UIImage? {
        cache.object(forKey: id as NSString)
    }

    static func set(_ image: UIImage, for id: String) {
        let cost = Int(image.size.width * image.size.height * image.scale * image.scale * 4)
        cache.setObject(image, forKey: id as NSString, cost: cost)
    }

    static func clear() {
        cache.removeAllObjects()
    }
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
                    .fill(Color.bg3)
                    .frame(width: single ? 200 : 116, height: single ? 150 : 116)
                    .overlay {
                        if failed {
                            Image(systemName: "photo").foregroundStyle(Color.text4)
                        } else {
                            ProgressView()
                        }
                    }
                    .accessibilityLabel(failed ? "Picture unavailable" : "Loading picture")
            }
        }
        .clipShape(.rect(cornerRadius: 12))
        .task(id: source) { await load() }
    }

    private func load() async {
        switch source {
        case .local(let i):
            image = i
        case .remote(let id):
            if let cached = PictureCache.image(for: id) {
                image = cached
                return
            }
            guard let api = model.api else {
                failed = true
                return
            }
            do {
                let data = try await api.media(id)
                guard let i = UIImage(data: data) else {
                    failed = true
                    return
                }
                PictureCache.set(i, for: id)
                image = i
            } catch {
                model.handleError(error)
                if !API.isCancellation(error) { failed = true }
            }
        }
    }
}

/// A picture full screen: pinch to look closer, share or save it from the top.
struct PictureViewer: View {
    let image: UIImage
    @Environment(\.dismiss) private var dismiss
    @State private var zoom: CGFloat = 1

    var body: some View {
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
            .background { Color.bg.ignoresSafeArea() }
            .overlay(alignment: .top) {
                HStack {
                    RoundButton(icon: "xmark", label: "Close") { dismiss() }
                    Spacer()
                    HeaderButtons {
                        ShareLink(item: Image(uiImage: image), preview: SharePreview("Picture", image: Image(uiImage: image))) {
                            HeaderIcon(name: "square.and.arrow.up")
                        }
                        .accessibilityLabel("Share")
                    }
                }
                .padding(.horizontal, 20)
                .padding(.top, 2)
            }
    }
}

/// The round "jump to latest" button, with a count of messages that arrived out of view.
struct JumpToLatest: View {
    let unseen: Int
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Image(systemName: "arrow.down")
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(Color.text1)
                .frame(width: 36, height: 36)
                .background(Color.pop, in: Circle())
                .overlay(Circle().strokeBorder(Color.line2))
        }
        .buttonStyle(.plain)
        .overlay(alignment: .topTrailing) {
            if unseen > 0 {
                Text("\(unseen)")
                    .font(.inter(10, .semibold)).monospacedDigit()
                    .foregroundStyle(Color.white)
                    .padding(.horizontal, 4)
                    .frame(minWidth: 16, minHeight: 16)
                    .background(Color.tIndigo, in: Capsule())
                    .offset(x: 4, y: -4)
            }
        }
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
/// the keyboard, and composer change the visible area; leave the reader alone once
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
            .defaultScrollAnchor(.top, for: .alignment)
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
