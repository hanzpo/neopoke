import SwiftUI
import UIKit

struct TaskDetailView: View {
    let id: Int
    @Environment(AppModel.self) private var model
    @State private var tab = "Conversation"
    @State private var toast: String?
    @State private var confirmClose = false
    @State private var showPrompt = false
    /// The model the agent is answering with, read off its transcript (the cached one at first,
    /// so the subtitle doesn't grow a beat after the page opens).
    @State private var modelName: String?

    init(id: Int) {
        self.id = id
        let cached = LastSeen.load("transcript.\(id)", as: [TranscriptEntry].self)
        _modelName = State(initialValue: cached?.last(where: { $0.model != nil })?.model.map(prettyModel))
    }

    private var task: AgentTask? { model.tasks.first { $0.id == id } }

    var body: some View {
        page.animation(.smooth(duration: 0.3), value: task == nil)
    }

    @ViewBuilder private var page: some View {
        if let t = task {
            VStack(spacing: 0) {
                // Title, status and model live in the navigation bar; the screen goes to the
                // conversation, terminal and activity. The prompt is one tap away in the menu.
                VStack(alignment: .leading, spacing: 8) {
                    // The status, composer and Done button already say what to do. A blocked
                    // agent task's question is just its last message, already in view; only a
                    // quick job's question isn't in the conversation.
                    if t.status == .blocked, !t.durable, let q = t.question {
                        question(q)
                    }
                    if let pr = t.pr { prBar(pr) }
                    Picker("View", selection: $tab) {
                        Text("Conversation").tag("Conversation")
                        if t.durable { Text("Terminal").tag("Terminal") }
                        Text("Activity").tag("Activity")
                    }
                    .pickerStyle(.segmented)
                    .sensoryFeedback(.selection, trigger: tab)
                }
                .padding(.horizontal, 16).padding(.top, 4).padding(.bottom, 8)

                // Cross-fade between the panes rather than cutting.
                Group {
                    switch tab {
                    case "Terminal": TerminalView(task: t, toast: $toast)
                    case "Activity": ActivityView(task: t)
                    default: ConversationView(task: t, modelName: $modelName)
                    }
                }
                .transition(.opacity)
                .animation(.smooth(duration: 0.22), value: tab)
            }
            .background(Color.bg)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { actions(t) }
            // Feel it when the agent finishes or gets stuck while you're watching.
            .sensoryFeedback(trigger: t.status) { _, new in
                new == .done ? .success : new == .blocked ? .warning : nil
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
            .sheet(isPresented: $showPrompt) {
                NavigationStack {
                    ScrollView {
                        Text(t.goal).font(.subheadline).foregroundStyle(Color.fgStrong).textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading).padding(16)
                    }
                    .background(Color.bg)
                    .navigationTitle("Prompt")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { showPrompt = false } } }
                }
                .presentationDetents([.medium, .large])
            }
            .confirmationDialog("Mark #\(t.id) done and close its window?", isPresented: $confirmClose, titleVisibility: .visible) {
                Button("Mark done", role: .destructive) { act { try await $0.close(t.id) } }
            }
        } else {
            ContentUnavailableView("Task not found", systemImage: "questionmark.square.dashed").background(Color.bg)
        }
    }

    @ToolbarContentBuilder private func actions(_ t: AgentTask) -> some ToolbarContent {
        ToolbarItem(placement: .principal) {
            VStack(spacing: 1) {
                Text(t.heading).font(.subheadline.weight(.semibold)).foregroundStyle(Color.fgStrong).lineLimit(1)
                    .contentTransition(.opacity)
                HStack(spacing: 4) {
                    StatusIcon(status: t.status, size: 9)
                    Text([t.status.word, modelName ?? (t.durable ? nil : "Quick job"), t.folder].compactMap { $0 }.joined(separator: " · "))
                        .font(.caption2).foregroundStyle(Color.fg2).lineLimit(1)
                        .contentTransition(.interpolate)
                }
            }
            .animation(.smooth(duration: 0.3), value: "\(t.heading)\(t.status.rawValue)\(modelName ?? "")")
            .frame(maxWidth: 230)
            .accessibilityElement(children: .combine)
        }
        ToolbarItem(placement: .topBarTrailing) {
            Menu {
                Button("Show prompt", systemImage: "text.quote") { showPrompt = true }
                if let pr = t.pr {
                    Link(destination: pr.url) { Label("Open pull request", systemImage: "arrow.triangle.pull") }
                }
                if t.status.live {
                    Button(t.durable ? "Interrupt \(t.agentLabel)" : "Stop", systemImage: "stop") { act { try await $0.stop(t.id) } }
                }
                if t.durable && t.window != nil {
                    Button(t.status == .done ? "Close window" : "Mark done", systemImage: "checkmark.circle") { confirmClose = true }
                }
                if t.status.finished {
                    Button(t.hidden == 1 ? "Unhide" : "Hide", systemImage: t.hidden == 1 ? "eye" : "eye.slash") {
                        act { try await $0.hide(t.id, t.hidden == 0); return t.hidden == 1 ? "Shown again." : "Hidden from the board." }
                    }
                }
                if let attach = t.attach {
                    Button("Copy attach command", systemImage: "doc.on.doc") { UIPasteboard.general.string = attach; toast = "Copied." }
                }
            } label: {
                Image(systemName: "ellipsis.circle")
            }
        }
        if t.durable && t.status == .awaiting {
            ToolbarItem(placement: .topBarTrailing) {
                Button("Done") { confirmClose = true }.fontWeight(.semibold).foregroundStyle(.white).buttonStyle(.glassProminent).tint(.accent)
            }
        }
    }

    private func act(_ body: @escaping (API) async throws -> String) {
        Task {
            var msg = ""
            let err = await model.run { msg = try await body($0) }
            toast = err ?? msg
        }
    }

    /// The task's PR, one tap from GitHub.
    private func prBar(_ pr: PullRequest) -> some View {
        Link(destination: pr.url) {
            HStack(spacing: 8) {
                PRIcon(pr: pr).font(.footnote.weight(.semibold))
                VStack(alignment: .leading, spacing: 1) {
                    Text(pr.title ?? "\(pr.repo)#\(pr.number)").font(.footnote.weight(.medium)).foregroundStyle(Color.fgStrong).lineLimit(1)
                    Text(["#\(pr.number)", pr.words, pr.branch].compactMap { $0?.isEmpty == false ? $0 : nil }.joined(separator: " · "))
                        .font(.caption2).foregroundStyle(Color.fg2).lineLimit(1)
                }
                Spacer(minLength: 0)
                ChecksIcon(pr: pr).font(.caption.weight(.bold))
                Image(systemName: "arrow.up.right").font(.caption2.weight(.semibold)).foregroundStyle(Color.fg3)
            }
            .padding(.horizontal, 10).padding(.vertical, 7)
            .background(Color.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
        .accessibilityLabel("Open pull request \(pr.number), \(pr.words)")
    }

    private func question(_ q: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            Image(systemName: "questionmark.circle.fill").foregroundStyle(Color.gYellow)
            Text(q).font(.footnote).foregroundStyle(Color.fgStrong).lineLimit(3)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 10).padding(.vertical, 8)
        .background(Color.gYellow.opacity(0.1), in: RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.gYellow.opacity(0.3)))
        .accessibilityLabel("Waiting on you: \(q)")
    }
}

/// Messages stay messages; runs of tool calls and results fold into one step group.
private enum Block: Hashable {
    case say(TranscriptEntry)
    case compact(TranscriptEntry)
    case steps([TranscriptEntry])
}

private func blocks(_ entries: [TranscriptEntry]) -> [Block] {
    var out: [Block] = []
    for e in entries {
        if e.kind == "text" { out.append(.say(e)); continue }
        if e.kind == "compact" { out.append(.compact(e)); continue }
        if case .steps(var items) = out.last {
            items.append(e)
            out[out.count - 1] = .steps(items)
        } else {
            out.append(.steps([e]))
        }
    }
    return out
}

struct ConversationView: View {
    let task: AgentTask
    @Binding var modelName: String?
    @Environment(AppModel.self) private var model
    @State private var entries: [TranscriptEntry]
    @State private var loaded: Bool
    @State private var draft = ""
    @State private var pending: [Sent] = []
    /// Photos attached in the composer, waiting to go with the next message.
    @State private var photos: [Photo] = []
    @State private var viewing: Viewed?
    @State private var toast: String?
    /// Same scrolling as the neo chat: see `PinnedToBottom`.
    @State private var atBottom = true
    @State private var position = ScrollPosition(edge: .bottom)

    init(task: AgentTask, modelName: Binding<String?>) {
        self.task = task
        _modelName = modelName
        // Opens on the transcript it last showed rather than an empty page that fills in.
        let cached = LastSeen.load("transcript.\(task.id)", as: [TranscriptEntry].self)
        _entries = State(initialValue: cached ?? [])
        _loaded = State(initialValue: cached != nil)
    }

    /// A message on its way: shown until the transcript has one more of your messages than
    /// it had when this was sent.
    private struct Sent: Identifiable {
        let id = UUID()
        let text: String
        let photos: [Photo]
        let base: Int
    }

    private var said: Int { entries.filter { $0.role == "user" && $0.kind == "text" }.count }

    private var canSend: Bool { task.durable ? task.window != nil : (task.status == .running || task.status == .blocked) }
    private var who: String { task.durable ? task.agentLabel : "Worker" }

    var body: some View {
        VStack(spacing: 0) {
        ScrollView {
                // Not lazy: animating to the bottom of a lazy stack lands on rows it hasn't
                // built yet and shows blank until the next scroll. The transcript is capped.
                VStack(alignment: .leading, spacing: 12) {
                    if loaded && entries.isEmpty && pending.isEmpty {
                        Text("Nothing yet. The conversation shows up once \(task.durable ? task.agentLabel : "the worker") has started.").font(.footnote).foregroundStyle(Color.fg3)
                    }
                    ForEach(Array(blocks(entries).enumerated()), id: \.offset) { _, b in
                        switch b {
                        case .say(let e): say(e)
                        case .compact(let e): CompactedView(entry: e)
                        case .steps(let items): StepsView(items: items)
                        }
                    }
                    ForEach(pending) { p in
                        VStack(alignment: .trailing, spacing: 4) {
                            if !p.photos.isEmpty {
                                PictureGrid(sources: p.photos.map { .local($0.image) }, alignment: .trailing) { viewing = Viewed(image: $0) }
                            }
                            if !p.text.isEmpty { sayText(p.text, you: true) }
                        }
                        .containerRelativeFrame(.horizontal, alignment: .trailing) { w, _ in w * 0.86 }
                        .frame(maxWidth: .infinity, alignment: .trailing)
                        .opacity(0.6)
                    }
                    if task.status == .running {
                        HStack(spacing: 6) {
                            StatusIcon(status: .running, size: 11)
                            Text("\(task.durable ? task.agentLabel : "The worker") is working").font(.footnote).foregroundStyle(Color.fg2)
                        }
                    }
                }
                .padding(16)
            }
            .pinnedToBottom($position, atBottom: $atBottom)
            .onChange(of: pending.count) { old, new in if new > old { withAnimation { position.scrollTo(edge: .bottom) } } }
            .scrollDismissesKeyboard(.interactively)
            .overlay(alignment: .bottomTrailing) {
                if !atBottom {
                    JumpToLatest(unseen: 0) { withAnimation { position.scrollTo(edge: .bottom) } }
                        .padding(.trailing, 14)
                        .padding(.bottom, 8)
                        .transition(.scale(scale: 0.6).combined(with: .opacity))
                }
            }
            .animation(.snappy(duration: 0.2), value: atBottom)
            // Stacked under the scroll view rather than floating over it in a safe-area inset: the
            // scroll view then ends exactly at the composer, so its bottom is always reachable
            // however the keyboard, tab bar and composer height change around it.
            if canSend {
                Composer(
                    placeholder: task.status == .blocked ? "Answer \(who)…" : task.status == .awaiting ? "Tell \(who) what to do next…" : task.durable ? "Message \(who)…" : "Steer the worker…",
                    text: $draft,
                    tray: photos.isEmpty ? nil : AnyView(PhotoTray(photos: $photos)),
                    leading: AnyView(AttachPhotos(photos: $photos, toast: $toast)),
                    ready: !photos.isEmpty
                ) { text in
                    let sent = Sent(text: text, photos: photos, base: said)
                    photos = []
                    pending.append(sent)
                    Task {
                        if let error = await model.run({ _ = try await $0.message(task.id, sent.text, images: sent.photos.map(\.data)) }) {
                            pending.removeAll { $0.id == sent.id }
                            if photos.isEmpty { photos = sent.photos }
                            toast = "Not sent: \(error)"
                        }
                    }
                }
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
        .task(id: task.id) {
            while !Task.isCancelled {
                if let api = model.api, let e = try? await api.transcript(task.id) {
                    if e.count != entries.count || e.last?.ts != entries.last?.ts { LastSeen.save(e, "transcript.\(task.id)") }
                    entries = e
                    loaded = true
                    if let m = e.last(where: { $0.model != nil })?.model { modelName = prettyModel(m) }
                    let said = e.filter { $0.role == "user" && $0.kind == "text" }.count
                    pending.removeAll { said > $0.base }
                }
                try? await Task.sleep(for: .seconds(2.5))
            }
        }
    }

    private func say(_ e: TranscriptEntry) -> some View {
        let you = e.role == "user"
        let text = you ? (e.text.components(separatedBy: "\n\nYou are durable task #").first ?? e.text) : e.text
        // Laid out like Messages: what you and neo sent on the right in blue, the replies on
        // the left in grey, a small label and time above each.
        return VStack(alignment: you ? .trailing : .leading, spacing: 3) {
            HStack(spacing: 6) {
                Text(you ? "You / neo" : who).font(.caption2.weight(.medium)).foregroundStyle(Color.fg2)
                if let d = e.ts?.date { Text(d.formatted(date: .omitted, time: .shortened)).font(.caption2).foregroundStyle(Color.fg3) }
            }
            .padding(.horizontal, 12)
            if let images = e.images, !images.isEmpty {
                PictureGrid(sources: images.map { .remote($0) }, alignment: you ? .trailing : .leading) { viewing = Viewed(image: $0) }
            }
            if !text.isEmpty || (e.images ?? []).isEmpty {
                sayText(text, you: you)
            }
        }
        .containerRelativeFrame(.horizontal, alignment: you ? .trailing : .leading) { w, _ in w * 0.86 }
        .frame(maxWidth: .infinity, alignment: you ? .trailing : .leading)
    }

    private func sayText(_ text: String, you: Bool) -> some View {
        Text(you ? AttributedString(text) : markdown(text))
            .font(.subheadline)
            .foregroundStyle(Color.white)
            .tint(you ? Color.white : Color.imsgLink)
            .textSelection(.enabled)
            .lineLimit(you ? 12 : nil)
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(you ? Color.imsgBlue : Color.imsgGrey, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
}

/// The agent compacted its context here; tapping shows its summary.
struct CompactedView: View {
    let entry: TranscriptEntry
    @State private var open = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button {
                withAnimation(.snappy) { open.toggle() }
            } label: {
                HStack(spacing: 10) {
                    Rectangle().fill(Color.fg3.opacity(0.4)).frame(height: 0.5)
                    Text(["Conversation compacted", entry.ts?.date?.formatted(date: .omitted, time: .shortened)].compactMap { $0 }.joined(separator: " · "))
                        .font(.caption2).foregroundStyle(Color.fg2).fixedSize()
                    Rectangle().fill(Color.fg3.opacity(0.4)).frame(height: 0.5)
                }
            }
            .buttonStyle(.plain)
            if open {
                Text(markdown(entry.text)).font(.footnote).foregroundStyle(Color.fg2).textSelection(.enabled)
            }
        }
        .padding(.vertical, 4)
    }
}

struct StepsView: View {
    let items: [TranscriptEntry]
    @State private var open = false

    var body: some View {
        let tools = items.filter { $0.kind == "tool" }
        let names = Array(NSOrderedSet(array: tools.map { String($0.text.split(separator: " ").first ?? "") })) as? [String] ?? []
        VStack(alignment: .leading, spacing: 4) {
            Button {
                withAnimation(.snappy) { open.toggle() }
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: "chevron.right").font(.caption2).rotationEffect(.degrees(open ? 90 : 0))
                    Text(tools.isEmpty ? "Thinking" : "\(tools.count) step\(tools.count == 1 ? "" : "s")").font(.footnote.weight(.medium))
                    Text(names.prefix(4).joined(separator: ", ")).font(.footnote).foregroundStyle(Color.fg3).lineLimit(1)
                    Spacer(minLength: 0)
                }
                .foregroundStyle(Color.fg2)
            }
            .buttonStyle(.plain)
            if open {
                ForEach(Array(items.enumerated()), id: \.offset) { _, s in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(s.kind == "tool" ? String(s.text.split(separator: " ").first ?? "") : s.kind)
                            .font(.caption.weight(.medium)).foregroundStyle(s.kind == "tool" ? Color.fgStrong : Color.fg3)
                            .frame(width: 70, alignment: .leading)
                        Text(s.kind == "tool" ? s.text.split(separator: " ", maxSplits: 1).dropFirst().joined() : s.text)
                            .font(.caption.monospaced()).foregroundStyle(Color.fg2).lineLimit(6)
                    }
                }
            }
        }
        .padding(10)
        .background(Color.bgSidebar, in: RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.line))
    }
}

struct TerminalView: View {
    let task: AgentTask
    @Binding var toast: String?
    @Environment(AppModel.self) private var model
    @State private var pane = 0
    @State private var screen = ""
    @State private var draft = ""

    var body: some View {
        VStack(spacing: 10) {
            Picker("Pane", selection: $pane) {
                Text(task.agentLabel).tag(0)
                Text("Shell").tag(1)
                Text("Dev server").tag(2)
            }
            .pickerStyle(.segmented)
            .padding(.horizontal, 16)
            ScrollViewReader { proxy in
                ScrollView([.vertical]) {
                    Text(screen.isEmpty ? (pane == 2 ? "No dev server running." : " ") : screen)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(Color.fg)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(12)
                    Color.clear.frame(height: 1).id("end")
                }
                .background(Color.termBg, in: RoundedRectangle(cornerRadius: 8))
                .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.line))
                .padding(.horizontal, 16)
                .onChange(of: screen) { proxy.scrollTo("end", anchor: .bottom) }
            }
        }
        .safeAreaInset(edge: .bottom) {
            if task.window != nil {
                VStack(spacing: 0) {
                    KeyBar(draft: $draft) { keys in
                        Task {
                            var msg = ""
                            let err = await model.run { api in msg = try await api.keys(task.id, pane: pane, keys) }
                            if let err { toast = err } else if keys.count > 1 || !isKeyName(keys[0]) { toast = msg }
                        }
                    }
                    Composer(placeholder: ["Message \(task.agentLabel)…", "Run a command…", "Start a dev server, e.g. npm run dev…"][pane], text: $draft, mono: pane != 0) { text in
                        Task {
                            var msg = ""
                            let err = await model.run { api in
                                msg = pane == 0 ? try await api.message(task.id, text) : pane == 1 ? try await api.shell(task.id, text) : try await api.dev(task.id, text)
                            }
                            toast = err ?? msg
                        }
                    }
                }
            }
        }
        .task(id: "\(task.id)-\(pane)") {
            while !Task.isCancelled {
                if let api = model.api, let s = try? await api.screen(task.id, pane: pane) {
                    screen = s.trimmingCharacters(in: .whitespacesAndNewlines)
                }
                try? await Task.sleep(for: .seconds(1.5))
            }
        }
    }
}

private struct Keycap: Identifiable {
    let key: String
    let label: String
    var id: String { key }
}

private let keyBar = [Keycap(key: "ctrl+c", label: "Ctrl+C"), Keycap(key: "escape", label: "Esc"), Keycap(key: "tab", label: "Tab"), Keycap(key: "up", label: "↑"), Keycap(key: "down", label: "↓"), Keycap(key: "enter", label: "Enter")]

private func isKeyName(_ s: String) -> Bool { keyBar.contains { $0.key == s } }

/// Keycaps for the keys interactive prompts and agents want, plus "Type", which sends the
/// draft as it is, with no Enter, for a prompt that wants a bare "y" or a name.
struct KeyBar: View {
    @Binding var draft: String
    let press: ([String]) -> Void

    private var typed: String { draft.trimmingCharacters(in: .newlines) }

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(keyBar) { k in
                    Button(k.label) { press([k.key]) }
                        .buttonStyle(KeycapStyle())
                        .accessibilityLabel(k.key)
                }
                if !typed.isEmpty {
                    Button {
                        let t = typed
                        draft = ""
                        press([t])
                    } label: {
                        Label("Type", systemImage: "keyboard")
                    }
                    .buttonStyle(KeycapStyle())
                    .accessibilityHint("Types the text without Enter")
                }
            }
            .padding(.horizontal, 16).padding(.vertical, 6)
        }
    }
}

/// A key on a keyboard: a lip along the bottom edge, as GitHub draws kbd.
struct KeycapStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 12, design: .monospaced))
            .foregroundStyle(Color.fg)
            .frame(minWidth: 30)
            .padding(.horizontal, 9).padding(.vertical, 5)
            .background(configuration.isPressed ? Color.surface2 : Color.surface, in: RoundedRectangle(cornerRadius: 7))
            .overlay(
                RoundedRectangle(cornerRadius: 7)
                    .strokeBorder(Color.line, lineWidth: 1)
            )
            .background(
                RoundedRectangle(cornerRadius: 7).fill(Color.line).offset(y: configuration.isPressed ? 0 : 1.5)
            )
            .offset(y: configuration.isPressed ? 1 : 0)
    }
}

struct ActivityView: View {
    let task: AgentTask
    @Environment(AppModel.self) private var model
    @State private var events: [TaskEvent] = []

    var body: some View {
        List {
            if let c = task.context {
                Section("Context from the chat") { Text(c).font(.footnote) }
            }
            Section("Events") {
                ForEach(events) { e in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(e.ts.date?.formatted(date: .omitted, time: .shortened) ?? "").font(.caption.monospacedDigit()).foregroundStyle(Color.fg3)
                        Text(e.kind).font(.caption).foregroundStyle(Color.fg3)
                        Text(e.text).font(.footnote).foregroundStyle(Color.fg)
                    }
                }
            }
            if let r = task.result ?? task.error {
                Section(task.error != nil ? "Error" : "Result") { Text(markdown(r)).font(.footnote) }
            }
        }
        .scrollContentBackground(.hidden)
        .task(id: task.id) {
            while !Task.isCancelled {
                if let api = model.api, let d = try? await api.detail(task.id) { events = d.events }
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }
}

/// The message bar that floats over chat and task screens: a Liquid Glass capsule with a
/// glass send button, so content scrolls underneath it.
struct Composer: View {
    let placeholder: String
    @Binding var text: String
    var mono = false
    /// a row above the text field, e.g. attached pictures
    var tray: AnyView? = nil
    /// before the text field, e.g. an attach button
    var leading: AnyView? = nil
    /// something besides text is ready to send
    var ready = false
    let send: (String) -> Void
    @FocusState private var focused: Bool
    @State private var sent = 0

    private var empty: Bool { text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !ready }

    var body: some View {
        GlassEffectContainer(spacing: 8) {
            VStack(alignment: .leading, spacing: 8) {
                if let tray { tray }
                HStack(alignment: .bottom, spacing: 8) {
                    if let leading { leading }
                    // The text and the send arrow share one glass capsule, as in Messages.
                    HStack(alignment: .bottom, spacing: 6) {
                        TextField(placeholder, text: $text, axis: .vertical)
                            .font(mono ? .system(.subheadline, design: .monospaced) : .body)
                            .lineLimit(1...6)
                            .focused($focused)
                            #if DEBUG
                            // Simulator testing: `-focusComposer YES` brings the keyboard up after launch.
                            .task {
                                guard UserDefaults.standard.bool(forKey: "focusComposer") else { return }
                                try? await Task.sleep(for: .seconds(3))
                                focused = true
                            }
                            #endif
                            .autocorrectionDisabled(mono)
                            .textInputAutocapitalization(mono ? .never : .sentences)
                            .padding(.vertical, 7)
                        Button {
                            let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
                            guard !t.isEmpty || ready else { return }
                            text = ""
                            sent += 1
                            send(t)
                        } label: {
                            Image(systemName: "arrow.up")
                                .font(.system(size: 15, weight: .bold))
                                .foregroundStyle(empty ? Color.fg3 : Color.white)
                                // The arrow kicks upward as the message goes.
                                .symbolEffect(.bounce.up, value: sent)
                                .frame(width: 30, height: 30)
                                .background(empty ? Color(white: 0.5, opacity: 0.3) : Color.imsgBlue, in: Circle())
                        }
                        .buttonStyle(.plain)
                        .disabled(empty)
                        .animation(.smooth(duration: 0.2), value: empty)
                        .sensoryFeedback(.impact(weight: .light), trigger: sent)
                        .accessibilityLabel("Send")
                    }
                    .padding(.leading, 16).padding(.trailing, 4).padding(.vertical, 4)
                    .glassEffect(.regular.interactive(), in: .rect(cornerRadius: 20))
                }
            }
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
    }
}
