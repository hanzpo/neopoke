import SwiftUI
import UIKit

struct TaskDetailView: View {
    let id: Int
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var tab: String = {
        #if DEBUG
        // Simulator testing: `-taskTab Terminal` opens a task on that tab.
        if let t = UserDefaults.standard.string(forKey: "taskTab") { return t }
        #endif
        return "Chat"
    }()
    @State private var toast: String?
    @State private var confirmClose = false
    @State private var confirmDelete = false
    @State private var showPrompt = false
    @State private var actionBusy = false
    /// The model the agent is answering with, read off its transcript (the cached one at first).
    @State private var modelName: String?

    init(id: Int) {
        self.id = id
        let cached = LastSeen.load("transcript.\(id)", as: [TranscriptEntry].self)
        _modelName = State(initialValue: cached?.last(where: { $0.model != nil })?.model.map(prettyModel))
    }

    private var task: AgentTask? { model.tasks.first { $0.id == id } }

    var body: some View {
        page
            .background { Color.bg.ignoresSafeArea() }
            .toolbar(.hidden, for: .navigationBar)
            .animation(.smooth(duration: 0.3), value: task == nil)
    }

    @ViewBuilder private var page: some View {
        if let t = task {
            VStack(spacing: 0) {
                PageHeader { actions(t) }
                VStack(alignment: .leading, spacing: 4) {
                    Text("#\(t.id)").font(.inter(13)).monospacedDigit().foregroundStyle(Color.text4)
                    HStack(alignment: .top, spacing: 10) {
                        StatusIcon(status: t.status, size: 20).padding(.top, 4)
                        Text(t.heading).font(.inter(22, .semibold)).tracking(-0.3).foregroundStyle(Color.text1).lineLimit(2)
                    }
                    .accessibilityElement(children: .combine)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 20)
                if t.status != .backlog {
                    FilterPills(items: t.durable ? ["Chat", "Terminal", "Activity"] : ["Chat", "Activity"], selection: $tab)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 16)
                        .padding(.top, 14)
                        .padding(.bottom, 10)
                }
                // A blocked agent task's question is its last message, already in view; only a
                // quick job's question isn't in the conversation.
                if t.loggedOut {
                    loggedOut(t).padding(.horizontal, 16).padding(.bottom, 8)
                } else if t.status == .blocked, !t.durable, tab == "Chat", let q = t.question {
                    question(q).padding(.horizontal, 16).padding(.bottom, 8)
                }
                Group {
                    if t.status == .backlog {
                        BacklogEditView(task: t, toast: $toast)
                    } else {
                        switch tab {
                        case "Terminal" where t.durable: TerminalView(task: t, toast: $toast)
                        case "Activity": ActivityView(task: t, modelName: modelName, toast: $toast)
                        default: ConversationView(task: t, modelName: $modelName)
                        }
                    }
                }
                .transition(.opacity)
                .animation(.smooth(duration: 0.22), value: tab)
            }
            // Feel it when the agent finishes or gets stuck while you're watching.
            .sensoryFeedback(trigger: t.status) { _, new in
                new == .done ? .success : new == .blocked ? .warning : nil
            }
            .toast($toast)
            .sheet(isPresented: $showPrompt) {
                VStack(spacing: 0) {
                    SheetHeader(title: "Prompt", close: { showPrompt = false }) { EmptyView() }
                    ScrollView {
                        Text(t.goal).font(.inter(16)).lineSpacing(3).foregroundStyle(Color.text1).textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 20).padding(.bottom, 24)
                    }
                }
                .background(Color.bg1)
                .presentationBackground(Color.bg1)
                .presentationDragIndicator(.hidden)
                .presentationDetents([.medium, .large])
            }
            .confirmationDialog("Mark #\(t.id) done and close its window?", isPresented: $confirmClose, titleVisibility: .visible) {
                Button("Mark done", role: .destructive) { act { try await $0.close(t.id) } }
            }
            .confirmationDialog("Delete backlog task #\(t.id)?", isPresented: $confirmDelete, titleVisibility: .visible) {
                Button("Delete", role: .destructive) {
                    act(onSuccess: { dismiss() }) {
                        try await $0.deleteTask(t.id)
                        return "Deleted #\(t.id)"
                    }
                }
            }
        } else {
            VStack(spacing: 0) {
                PageHeader { EmptyView() }
                Text("Task not found").font(.inter(15)).foregroundStyle(Color.text3)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
    }

    private func actions(_ t: AgentTask) -> some View {
        HeaderButtons {
            if t.durable && t.status == .backlog {
                Button { act { _ = try await $0.startTask(t.id); return "Started #\(t.id)" } } label: { HeaderIcon(name: "play.fill") }
                    .disabled(actionBusy)
                    .accessibilityLabel("Start agent")
            }
            if t.durable && t.status == .awaiting {
                Button { confirmClose = true } label: { HeaderIcon(name: "checkmark") }
                    .disabled(actionBusy)
                    .accessibilityLabel("Mark done")
            }
            Menu {
                Button("Show prompt", systemImage: "text.quote") { showPrompt = true }
                if t.status == .backlog {
                    Button("Start agent", systemImage: "play.fill") { act { _ = try await $0.startTask(t.id); return "Started #\(t.id)" } }
                        .disabled(actionBusy)
                    Button("Delete", systemImage: "trash", role: .destructive) { confirmDelete = true }
                        .disabled(actionBusy)
                }
                if t.worktreeState == "kept" {
                    Button("Remove worktree", systemImage: "trash", role: .destructive) { act { try await $0.removeWorktree(t.id) } }
                        .disabled(actionBusy)
                }
                if let pr = t.pr {
                    Link(destination: pr.url) { Label("Open pull request", systemImage: "arrow.triangle.pull") }
                }
                if t.status.live {
                    Button(t.durable ? "Interrupt \(t.agentLabel)" : "Stop", systemImage: "stop") { act { try await $0.stop(t.id) } }
                        .disabled(actionBusy)
                }
                if t.durable && t.window != nil {
                    Button(t.status == .done ? "Close window" : "Mark done", systemImage: "checkmark.circle") { confirmClose = true }
                        .disabled(actionBusy)
                }
                if t.status.finished {
                    Button(t.hidden == 1 ? "Unhide" : "Hide", systemImage: t.hidden == 1 ? "eye" : "eye.slash") {
                        act { try await $0.hide(t.id, t.hidden == 0); return t.hidden == 1 ? "Shown again." : "Hidden from the board." }
                    }
                    .disabled(actionBusy)
                }
                if let attach = t.attach {
                    Button("Copy attach command", systemImage: "doc.on.doc") { UIPasteboard.general.string = attach; toast = "Copied." }
                }
            } label: {
                HeaderIcon(name: "ellipsis")
            }
            .accessibilityLabel("More")
        }
    }

    private func act(onSuccess: (() -> Void)? = nil, _ body: @escaping (API) async throws -> String) {
        guard !actionBusy else { return }
        actionBusy = true
        Task {
            defer { actionBusy = false }
            var msg = ""
            let err = await model.run { msg = try await body($0) }
            if let err {
                toast = err
            } else {
                if !msg.isEmpty { model.show(msg) }
                onSuccess?()
            }
        }
    }

    /// The agent's Claude login lapsed; sign it in again and tell it to carry on.
    private func loggedOut(_ t: AgentTask) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .top, spacing: 8) {
                StatusIcon(status: .blocked, size: 15).padding(.top, 2)
                Text("\(t.agentLabel) is logged out on the server.")
                    .font(.inter(15)).foregroundStyle(Color.text1)
            }
            ClaudeLogin(host: t.host ?? "ec2") {
                act { try await $0.message(t.id, "You're logged in again. Carry on where you left off.") }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func question(_ q: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            StatusIcon(status: .blocked, size: 15).padding(.top, 2)
            Text(q).font(.inter(15)).foregroundStyle(Color.text1).lineLimit(3)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12).padding(.vertical, 10)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
        .accessibilityLabel("Waiting on you: \(q)")
    }
}

/// Messages stay messages; runs of tool calls and results fold into one step group.
private enum Block: Hashable {
    case say(TranscriptEntry)
    case compact(TranscriptEntry)
    case steps([TranscriptEntry])

    /// the agent's own: its replies and its steps
    var agent: Bool {
        switch self {
        case .say(let e): e.role != "user"
        case .steps: true
        case .compact: false
        }
    }

    var date: Date? {
        switch self {
        case .say(let e), .compact(let e): e.ts?.date
        case .steps(let items): items.first?.ts?.date
        }
    }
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
    @Environment(\.scenePhase) private var phase
    @State private var entries: [TranscriptEntry]
    @State private var loaded: Bool
    @State private var loadError: String?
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
                VStack(alignment: .leading, spacing: 16) {
                    if let loadError {
                        Text(loadError).font(.inter(14)).foregroundStyle(Color.tRed)
                    }
                    if !loaded && entries.isEmpty && loadError == nil {
                        HStack {
                            Spacer()
                            ProgressView()
                            Spacer()
                        }
                        .padding(.vertical, 32)
                    } else if loaded && entries.isEmpty && pending.isEmpty && loadError == nil && task.status != .running {
                        Text("No messages yet.").font(.inter(15)).foregroundStyle(Color.text3)
                            .padding(.top, 12)
                    }
                    let all = blocks(entries)
                    ForEach(Array(all.enumerated()), id: \.offset) { i, b in
                        if b.agent && (i == 0 || !all[i - 1].agent) {
                            VStack(alignment: .leading, spacing: 6) {
                                Who(name: who, time: b.date) { InitialAvatar(name: who) }
                                block(b)
                            }
                        } else {
                            block(b)
                        }
                    }
                    ForEach(pending) { p in
                        VStack(alignment: .trailing, spacing: 6) {
                            if !p.photos.isEmpty {
                                PictureGrid(sources: p.photos.map { .local($0.image) }, alignment: .trailing) { viewing = Viewed(image: $0) }
                            }
                            if !p.text.isEmpty { MessageText(text: p.text, mine: true) }
                        }
                        .padding(.leading, 40)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                        .opacity(0.6)
                    }
                    if task.status == .running {
                        Text("Thinking…").font(.inter(15, .medium)).foregroundStyle(Color.text3)
                            .padding(.leading, MessageText.inset)
                            .accessibilityLabel("\(task.durable ? task.agentLabel : "The worker") is working")
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 16)
            }
            .pinnedToBottom($position, atBottom: $atBottom)
            .onChange(of: pending.count) { old, new in if new > old { withAnimation { position.scrollTo(edge: .bottom) } } }
            .scrollDismissesKeyboard(.interactively)
            .overlay(alignment: .bottomTrailing) {
                if !atBottom {
                    JumpToLatest(unseen: 0) { withAnimation { position.scrollTo(edge: .bottom) } }
                        .padding(.trailing, 16)
                        .padding(.bottom, 8)
                        .transition(.opacity)
                }
            }
            .animation(.snappy(duration: 0.2), value: atBottom)
            // Stacked under the scroll view rather than floating over it in a safe-area inset: the
            // scroll view then ends exactly at the composer, so its bottom is always reachable
            // however the keyboard and composer height change around it.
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
                            if draft.isEmpty { draft = sent.text }
                            if photos.isEmpty { photos = sent.photos }
                            toast = "Not sent: \(error)"
                        }
                    }
                }
            }
        }
        .toast($toast)
        .fullScreenCover(item: $viewing) { PictureViewer(image: $0.image) }
        .task(id: "\(task.id)-\(phase == .active)-\(task.status.rawValue)-\(task.window ?? "")") {
            guard phase == .active else { return }
            await fetchTranscript()
            guard !(task.status.finished && task.window == nil) else { return }
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(2.5))
                if Task.isCancelled { break }
                await fetchTranscript()
            }
        }
    }

    private func fetchTranscript() async {
        guard let api = model.api else { return }
        do {
            let e = try await api.transcript(task.id)
            if e.count != entries.count || e.last?.ts != entries.last?.ts { LastSeen.save(e, "transcript.\(task.id)") }
            entries = e
            loaded = true
            loadError = nil
            if let m = e.last(where: { $0.model != nil })?.model { modelName = prettyModel(m) }
            let said = e.filter { $0.role == "user" && $0.kind == "text" }.count
            pending.removeAll { said > $0.base }
        } catch {
            if let msg = model.handleError(error), entries.isEmpty {
                loadError = msg
            }
        }
    }

    @ViewBuilder private func block(_ b: Block) -> some View {
        switch b {
        case .say(let e): say(e)
        case .compact(let e): CompactedView(entry: e)
        case .steps(let items): StepsView(items: items)
        }
    }

    private func say(_ e: TranscriptEntry) -> some View {
        let you = e.role == "user"
        let text = you ? (e.text.components(separatedBy: "\n\nYou are durable task #").first ?? e.text) : e.text
        return VStack(alignment: you ? .trailing : .leading, spacing: 6) {
            if let images = e.images, !images.isEmpty {
                PictureGrid(sources: images.map { .remote($0) }, alignment: you ? .trailing : .leading) { viewing = Viewed(image: $0) }
                    .padding(.leading, you ? 0 : MessageText.inset)
            }
            if !text.isEmpty || (e.images ?? []).isEmpty {
                MessageText(text: text, mine: you)
                    .lineLimit(you ? 12 : nil)
                    .contextMenu {
                        Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = text }
                        if let d = e.ts?.date {
                            Text("\(you ? "You / neo" : who) · \(d.formatted(date: .abbreviated, time: .shortened))")
                        }
                    }
            }
        }
        .padding(.leading, you ? 40 : 0)
        .frame(maxWidth: .infinity, alignment: you ? .trailing : .leading)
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
                    Rectangle().fill(Color.line2).frame(height: 1)
                    Text(["Conversation compacted", entry.ts?.date?.formatted(date: .omitted, time: .shortened)].compactMap { $0 }.joined(separator: " · "))
                        .font(.inter(12)).foregroundStyle(Color.text4).fixedSize()
                    Rectangle().fill(Color.line2).frame(height: 1)
                }
            }
            .buttonStyle(.plain)
            if open {
                Text(markdown(entry.text, size: 14)).font(.inter(14)).foregroundStyle(Color.text3).textSelection(.enabled)
                    .padding(.horizontal, 12)
            }
        }
    }
}

struct StepsView: View {
    let items: [TranscriptEntry]
    @State private var open = false

    var body: some View {
        let tools = items.filter { $0.kind == "tool" }
        let names = Array(NSOrderedSet(array: tools.map { String($0.text.split(separator: " ").first ?? "") })) as? [String] ?? []
        VStack(alignment: .leading, spacing: 8) {
            Button {
                withAnimation(.snappy) { open.toggle() }
            } label: {
                HStack(spacing: 6) {
                    Text(tools.isEmpty ? "Thought" : "\(tools.count) step\(tools.count == 1 ? "" : "s")")
                        .font(.inter(15, .medium)).foregroundStyle(Color.text3)
                    Text(names.prefix(4).joined(separator: ", ")).font(.inter(15)).foregroundStyle(Color.text4).lineLimit(1)
                    Image(systemName: "chevron.right").font(.system(size: 10, weight: .semibold)).foregroundStyle(Color.text4)
                        .rotationEffect(.degrees(open ? 90 : 0))
                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if open {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(Array(items.enumerated()), id: \.offset) { _, s in
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Text(s.kind == "tool" ? String(s.text.split(separator: " ").first ?? "") : s.kind)
                                .font(.inter(13, .medium)).foregroundStyle(s.kind == "tool" ? Color.text2 : Color.text4)
                                .frame(width: 64, alignment: .leading)
                            Text(s.kind == "tool" ? s.text.split(separator: " ", maxSplits: 1).dropFirst().joined() : s.text)
                                .font(.mono(12)).foregroundStyle(Color.text3).lineLimit(6)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(.leading, MessageText.inset)
        .padding(.trailing, 12)
    }
}

struct TerminalView: View {
    let task: AgentTask
    @Binding var toast: String?
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var pane = 0
    @State private var screen = ""
    @State private var draft = ""

    private var panes: [String] { [task.agentLabel, "Shell", "Dev server"] }

    var body: some View {
        VStack(spacing: 0) {
            FilterPills(items: panes, selection: Binding(get: { panes[pane] }, set: { pane = panes.firstIndex(of: $0) ?? 0 }), compact: true)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.bottom, 8)
            ScrollViewReader { proxy in
                ScrollView([.vertical]) {
                    Text(screen.isEmpty ? (pane == 2 ? "No dev server running." : " ") : screen)
                        .font(.mono(11))
                        .foregroundStyle(Color.text2)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(12)
                    Color.clear.frame(height: 1).id("end")
                }
                .scrollDismissesKeyboard(.interactively)
                .background(Color.termBg, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color.line2))
                .padding(.horizontal, 16)
                .onChange(of: screen) { proxy.scrollTo("end", anchor: .bottom) }
            }
            if task.window != nil {
                KeyBar(draft: $draft) { keys in
                    Task {
                        var msg = ""
                        let err = await model.run(refreshTasks: false) { api in msg = try await api.keys(task.id, pane: pane, keys) }
                        if let err { toast = err } else if keys.count > 1 || !isKeyName(keys[0]) { toast = msg }
                    }
                }
                Composer(placeholder: ["Message \(task.agentLabel)…", "Run a command…", "Start a dev server, e.g. npm run dev…"][pane], text: $draft, mono: pane != 0) { text in
                    Task {
                        var msg = ""
                        let err = await model.run(refreshTasks: pane == 0) { api in
                            msg = pane == 0 ? try await api.message(task.id, text) : pane == 1 ? try await api.shell(task.id, text) : try await api.dev(task.id, text)
                        }
                        if let err {
                            if draft.isEmpty { draft = text }
                            toast = err
                        } else {
                            toast = msg
                        }
                    }
                }
            } else {
                Color.clear.frame(height: 8)
            }
        }
        .task(id: "\(task.id)-\(pane)-\(phase == .active)-\(task.status.rawValue)-\(task.window ?? "")") {
            guard phase == .active else { return }
            await fetchScreen()
            guard !(task.status.finished && task.window == nil) else { return }
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(1.5))
                if Task.isCancelled { break }
                await fetchScreen()
            }
        }
    }

    private func fetchScreen() async {
        guard let api = model.api else { return }
        do {
            let s = try await api.screen(task.id, pane: pane)
            screen = s.trimmingCharacters(in: .whitespacesAndNewlines)
        } catch {
            model.handleError(error)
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

/// Keys that interactive prompts and agents want, plus "Type", which sends the draft as it
/// is, with no Enter, for a prompt that wants a bare "y" or a name.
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
            .padding(.horizontal, 16).padding(.top, 10).padding(.bottom, 2)
        }
    }
}

struct KeycapStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.mono(12))
            .foregroundStyle(Color.text2)
            .frame(minWidth: 26)
            .padding(.horizontal, 9)
            .frame(height: 28)
            .background(configuration.isPressed ? Color.active : Color.clear, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 6, style: .continuous).strokeBorder(Color.line3))
            .contentShape(Rectangle())
    }
}

struct ActivityView: View {
    let task: AgentTask
    let modelName: String?
    @Binding var toast: String?
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var events: [TaskEvent] = []
    @State private var loaded = false
    @State private var loadError: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                SectionLabel("Properties").padding(.bottom, 6)
                prop("Status") {
                    HStack(spacing: 8) {
                        StatusIcon(status: task.status, size: 14)
                        Text(task.status.word)
                    }
                }
                prop("Runs") {
                    Text(task.durable ? "\(task.agentLabel) on \(task.place.name)" : "Quick job")
                }
                if let modelName {
                    prop("Model") { Text(modelName) }
                }
                if let pr = task.pr {
                    prop("Pull request") {
                        Link(destination: pr.url) {
                            VStack(alignment: .leading, spacing: 3) {
                                HStack(spacing: 6) {
                                    PRIcon(pr: pr).font(.system(size: 12, weight: .semibold))
                                    Text(pr.title ?? "\(pr.repo)#\(pr.number)").foregroundStyle(Color.text1).lineLimit(2).multilineTextAlignment(.leading)
                                }
                                Text(["#\(pr.number)", pr.words, pr.branch].compactMap { $0?.isEmpty == false ? $0 : nil }.joined(separator: " · "))
                                    .font(.inter(13)).foregroundStyle(Color.text3).lineLimit(2).multilineTextAlignment(.leading)
                            }
                        }
                        .accessibilityLabel("Open pull request \(pr.number), \(pr.words)")
                    }
                }
                if task.durable, let repo = task.repo, !repo.isEmpty {
                    prop("Repository") { Text(repo).font(.mono(13)).foregroundStyle(Color.text2) }
                }
                if task.durable, let branch = task.branch, !branch.isEmpty {
                    prop("Branch") { Text(branch).font(.mono(13)).foregroundStyle(Color.text2) }
                }
                if task.durable, task.worktreeState == "kept" {
                    prop("Worktree") {
                        Button("Remove kept worktree", role: .destructive) {
                            Task {
                                var msg = ""
                                let err = await model.run { msg = try await $0.removeWorktree(task.id) }
                                toast = err ?? msg
                            }
                        }
                        .font(.inter(14, .medium))
                    }
                }
                if task.durable, let cwd = task.cwd {
                    prop("Folder") { Text(cwd).font(.mono(13)).foregroundStyle(Color.text2) }
                }
                prop(task.finishedAt != nil ? "Finished" : task.startedAt != nil ? "Started" : "Queued") {
                    Text(when)
                }
                if let attach = task.attach {
                    prop("Attach") {
                        Button {
                            UIPasteboard.general.string = attach
                            toast = "Copied."
                        } label: {
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                Text(attach).font(.mono(13)).foregroundStyle(Color.text2).multilineTextAlignment(.leading)
                                Image(systemName: "doc.on.doc").font(.system(size: 12)).foregroundStyle(Color.text4)
                            }
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Copy attach command")
                    }
                }
                if let c = task.context {
                    SectionLabel("Context").padding(.top, 24).padding(.bottom, 8)
                    Text(c).font(.inter(15)).lineSpacing(3).foregroundStyle(Color.text2)
                }
                SectionLabel("Activity").padding(.top, 24).padding(.bottom, 6)
                if let loadError {
                    Text(loadError).font(.inter(14)).foregroundStyle(Color.tRed).padding(.vertical, 6)
                } else if !loaded {
                    ProgressView().controlSize(.small).padding(.vertical, 8)
                } else if events.isEmpty {
                    Text("No activity yet.").font(.inter(14)).foregroundStyle(Color.text3).padding(.vertical, 6)
                } else {
                    ForEach(events) { e in
                        HStack(alignment: .firstTextBaseline, spacing: 12) {
                            Text(e.ts.date?.formatted(date: .omitted, time: .shortened) ?? "")
                                .font(.inter(14)).monospacedDigit().foregroundStyle(Color.text3)
                                .frame(width: 96, alignment: .leading)
                            Text(e.text).font(.inter(15)).foregroundStyle(Color.text1)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                        .padding(.vertical, 7)
                        .accessibilityElement(children: .combine)
                    }
                }
                if let r = task.result ?? task.error {
                    SectionLabel(task.error != nil ? "Error" : "Result").padding(.top, 24).padding(.bottom, 8)
                    Text(markdown(r, size: 15)).font(.inter(15)).lineSpacing(3)
                        .foregroundStyle(task.error != nil ? Color.tRed : Color.text2).tint(Color.link)
                }
            }
            .padding(.horizontal, 20)
            .padding(.top, 6)
            .padding(.bottom, 32)
        }
        .scrollDismissesKeyboard(.interactively)
        .task(id: "\(task.id)-\(phase == .active)-\(task.status.rawValue)-\(task.window ?? "")") {
            guard phase == .active else { return }
            await fetchDetail()
            guard !(task.status.finished && task.window == nil) else { return }
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(3))
                if Task.isCancelled { break }
                await fetchDetail()
            }
        }
    }

    private func fetchDetail() async {
        guard let api = model.api else { return }
        do {
            let d = try await api.detail(task.id)
            events = d.events
            loaded = true
            loadError = nil
        } catch {
            if let msg = model.handleError(error) {
                loadError = msg
                loaded = true
            }
        }
    }

    private var when: String {
        let at = (task.finishedAt ?? task.startedAt ?? task.createdAt).date
        var out = at?.formatted(date: .abbreviated, time: .shortened) ?? ""
        if task.finishedAt == nil, let started = task.startedAt?.date {
            let s = max(0, Date().timeIntervalSince(started))
            let took = s < 60 ? "\(Int(s))s" : s < 3600 ? "\(Int((s / 60).rounded()))m" : "\(Int(s / 3600))h \(Int((s.truncatingRemainder(dividingBy: 3600) / 60).rounded()))m"
            out += " · \(took)"
        }
        return out
    }

    private func prop<V: View>(_ label: String, @ViewBuilder _ value: () -> V) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Text(label).font(.inter(14)).foregroundStyle(Color.text3)
                .frame(width: 96, alignment: .leading)
            value()
                .font(.inter(15))
                .foregroundStyle(Color.text1)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.vertical, 7)
    }
}

private struct BacklogEditView: View {
    let task: AgentTask
    @Binding var toast: String?
    @Environment(AppModel.self) private var model
    @State private var draft = ""
    @State private var busy = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                SectionLabel("Prompt")
                TextField("Describe what the agent should do", text: $draft, axis: .vertical)
                    .font(.inter(16))
                    .foregroundStyle(Color.text1)
                    .lineLimit(5...12)
                    .padding(12)
                    .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
                HStack(spacing: 10) {
                    Button("Save") { save(start: false) }
                        .buttonStyle(.bordered)
                        .disabled(busy || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    Button("Start agent") { save(start: true) }
                        .buttonStyle(.borderedProminent)
                        .tint(.tIndigo)
                        .disabled(busy)
                }
            }
            .padding(20)
        }
        .scrollDismissesKeyboard(.interactively)
        .onAppear { draft = task.goal }
    }

    private func save(start: Bool) {
        busy = true
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        Task {
            let err = await model.run { api in
                if !text.isEmpty && text != task.goal {
                    _ = try await api.editTask(task.id, goal: text)
                }
                if start {
                    _ = try await api.startTask(task.id)
                }
            }
            busy = false
            toast = err ?? (start ? "Started #\(task.id)" : "Saved")
        }
    }
}

/// The message box under chat and task screens: the text on top, attach and send under it.
struct Composer: View {
    let placeholder: String
    @Binding var text: String
    var mono = false
    /// a row above the text field, e.g. attached pictures
    var tray: AnyView? = nil
    /// at the left of the bottom row, e.g. an attach button
    var leading: AnyView? = nil
    /// something besides text is ready to send
    var ready = false
    let send: (String) -> Void
    @FocusState private var focused: Bool
    @State private var sent = 0

    private var empty: Bool { text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !ready }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let tray { tray }
            TextField("", text: $text, prompt: Text(placeholder).foregroundStyle(Color.text4), axis: .vertical)
                .font(mono ? .mono(14) : .inter(16))
                .foregroundStyle(Color.text1)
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
                .padding(.trailing, 4)
            HStack(spacing: 8) {
                if let leading { leading }
                Spacer(minLength: 0)
                Button {
                    let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
                    guard !t.isEmpty || ready else { return }
                    text = ""
                    sent += 1
                    send(t)
                } label: {
                    Image(systemName: "arrow.up")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(empty ? Color.text4 : Color.onSend)
                        .frame(width: 28, height: 28)
                        .background(empty ? Color.ink(0.08) : Color.sendFill, in: Circle())
                }
                .buttonStyle(.plain)
                .disabled(empty)
                .animation(.smooth(duration: 0.15), value: empty)
                .sensoryFeedback(.impact(weight: .light), trigger: sent)
                .accessibilityLabel("Send")
            }
        }
        .padding(EdgeInsets(top: 14, leading: 14, bottom: 10, trailing: 10))
        .background(Color.bg2, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 22, style: .continuous).strokeBorder(Color.line2))
        .contentShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
        .onTapGesture { focused = true }
        .padding(.horizontal, 12)
        .padding(.top, 8)
        .padding(.bottom, 8)
    }
}
