import SwiftUI

/// Durable (agent) tasks grouped by status, what needs Hanz first.
struct BoardView: View {
    @Environment(AppModel.self) private var model
    @State private var showUsage: Bool = {
        #if DEBUG
        // Simulator testing: `-sheet usage` opens the usage sheet on launch.
        return UserDefaults.standard.string(forKey: "sheet") == "usage"
        #else
        return false
        #endif
    }()
    @State private var deletingTask: AgentTask?

    private let sections: [(String, [Status])] = [
        ("Needs you", [.blocked]),
        ("Awaiting instructions", [.awaiting]),
        ("Working", [.running]),
        ("Queued", [.queued]),
        ("Backlog", [.backlog]),
        ("Finished", [.done, .failed, .stopped]),
    ]

    var body: some View {
        @Bindable var model = model
        let list = model.agentsMode == "List"
        let shown = list ? model.visible : model.durable
        NavigationStack(path: $model.boardPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Agents") {
                    RoundButton(icon: "gauge.with.dots.needle.33percent", label: "Usage") { showUsage = true }
                }
                FilterPills(items: ["Board", "List", "Chats"], selection: $model.agentsMode)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
                if model.agentsMode == "Chats" {
                    ChatsList()
                } else {
                    List {
                        if let e = model.error {
                            ErrorRow(e)
                        }
                        if !model.loaded && shown.isEmpty && model.error == nil {
                            HStack {
                                Spacer()
                                ProgressView()
                                Spacer()
                            }
                            .plainRow(top: 36, bottom: 24, horizontal: 20)
                        } else if model.loaded && shown.isEmpty && model.error == nil {
                            Text(list ? "No tasks yet." : "No active agent tasks.")
                                .font(.inter(15)).foregroundStyle(Color.text3)
                                .plainRow(top: 24, bottom: 24, horizontal: 20)
                        }
                        ForEach(sections, id: \.0) { title, statuses in
                            let items = shown.filter { statuses.contains($0.status) }
                            if !items.isEmpty {
                                GroupHead(status: statuses[0], title: title, count: items.count) {
                                    if title == "Finished" {
                                        Button("Hide all") {
                                            Task {
                                                if let err = await model.run({ try await $0.hideFinished(kind: list ? nil : "durable") }) {
                                                    model.show(err)
                                                }
                                            }
                                        }
                                        .buttonStyle(.plain)
                                        .font(.inter(13, .medium))
                                        .foregroundStyle(Color.text3)
                                    }
                                }
                                .plainRow(top: 8, bottom: 4, horizontal: 20)
                                ForEach(items.prefix(title == "Finished" ? (list ? 50 : 30) : 200)) { t in
                                    Group {
                                        if list {
                                            Button { model.boardPath.append(t.id) } label: { TaskRow(task: t, line: model.lines[t.id]) }
                                                .plainRow(top: 8, bottom: 8, horizontal: 20)
                                        } else {
                                            Button { model.boardPath.append(t.id) } label: { TaskCard(task: t) }
                                                .plainRow(top: 4, bottom: 4)
                                        }
                                    }
                                    .buttonStyle(.plain)
                                    .swipeActions {
                                        if t.status == .backlog {
                                            Button("Start") {
                                                Task {
                                                    let err = await model.run { _ = try await $0.startTask(t.id) }
                                                    model.show(err ?? "Started #\(t.id)")
                                                }
                                            }
                                            .tint(.tIndigo)
                                            Button("Delete", role: .destructive) { deletingTask = t }
                                        }
                                        if t.status.finished {
                                            Button("Hide") {
                                                Task {
                                                    if let err = await model.run({ try await $0.hide(t.id, true) }) {
                                                        model.show(err)
                                                    }
                                                }
                                            }
                                            .tint(.swipeNeutral)
                                        }
                                    }
                                }
                            }
                        }
                    }
                    .plainList()
                    // Tasks glide between sections as their status changes instead of jumping.
                    .animation(.smooth(duration: 0.4), value: shown.map { "\($0.id)\($0.status.rawValue)" })
                    .refreshable { await model.refresh() }
                }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            // A tapped "needs you" notification opens its task.
            .onChange(of: model.openTask, initial: true) {
                guard let id = model.openTask else { return }
                model.openTask = nil
                #if DEBUG
                // Simulator testing: `-pushAfter 2` opens `-task` 2s after launch, as a tap would.
                let after = UserDefaults.standard.double(forKey: "pushAfter")
                if after > 0 {
                    Task { try? await Task.sleep(for: .seconds(after)); model.boardPath = [id] }
                    return
                }
                #endif
                model.boardPath = [id]
            }
            .confirmationDialog(
                deletingTask.map { "Delete backlog task #\($0.id)?" } ?? "",
                isPresented: Binding(get: { deletingTask != nil }, set: { if !$0 { deletingTask = nil } }),
                titleVisibility: .visible
            ) {
                Button("Delete", role: .destructive) {
                    guard let t = deletingTask else { return }
                    deletingTask = nil
                    Task {
                        let err = await model.run { try await $0.deleteTask(t.id) }
                        model.show(err ?? "Deleted #\(t.id)")
                    }
                }
            }
            .sheet(isPresented: $showUsage) {
                UsageView().presentationDetents([.medium, .large])
            }
        }
    }
}

struct TaskCard: View {
    let task: AgentTask

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text("#\(task.id)").font(.inter(12)).monospacedDigit().foregroundStyle(Color.text4)
                Spacer(minLength: 0)
                if task.durable {
                    Text(String(task.agentLabel.prefix(1)))
                        .font(.inter(9, .semibold)).foregroundStyle(Color.text2)
                        .frame(width: 16, height: 16)
                        .background(Color.ink(0.1), in: Circle())
                }
            }
            .frame(height: 22)
            Text(task.heading).font(.inter(15, .medium)).foregroundStyle(Color.text2).lineLimit(3)
                .lineSpacing(2)
                .padding(.vertical, 2)
            if task.status == .blocked, let q = task.question {
                Text(q).font(.inter(14)).foregroundStyle(Color.text3).lineLimit(2).lineSpacing(2)
            }
            if task.durable {
                FlowLayout(spacing: 4) {
                    PillIcon(name: task.place.icon)
                        .foregroundStyle(Color.text3)
                        .frame(width: 24, height: 24)
                        .overlay(Circle().strokeBorder(Color.line2))
                        .accessibilityLabel(task.place.name)
                    if task.status == .failed { Pill(text: "Failed") { PillDot(color: .tRed) } }
                    if task.status == .stopped { Pill(text: "Stopped") { PillDot(color: .text3) } }
                    if let folder = task.folder { Pill(text: folder) { PillDot(color: PillDot.color(for: folder)) } }
                    if let pr = task.pr { PRPill(pr: pr) }
                }
                .padding(.top, 10)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(EdgeInsets(top: 8, leading: 12, bottom: 12, trailing: 12))
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
        .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
    }
}

struct UsageView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var loading = false
    @State private var error: String?

    /// Agents in use: a reading in the last 3 days, or the default agent.
    private var agents: [Usage.Agent] {
        let order = model.agents.map(\.id)
        let main = model.agents.first { $0.default }?.id
        return (model.usage?.agents ?? []).filter { a in
            guard !a.windows.isEmpty else { return false }
            if a.id == main { return true }
            guard let at = a.at?.date else { return false }
            return Date().timeIntervalSince(at) <= 3 * 86400
        }.sorted {
            (order.firstIndex(of: $0.id) ?? .max, $0.id) < (order.firstIndex(of: $1.id) ?? .max, $1.id)
        }
    }

    private var goWindows: [(label: String, window: Usage.GoWindow)] {
        guard let g = model.usage?.go else { return [] }
        let now = Date()
        let all: [(String, Usage.GoWindow?)] = [("5 hours", g.rolling), ("Week", g.weekly), ("Month", g.monthly)]
        return all.compactMap { label, w in
            guard let w else { return nil }
            if let d = w.resetsAt?.date, d <= now { return nil }
            return (label, w)
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Usage", close: { dismiss() }) { EmptyView() }
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if let error {
                        Text(error).font(.inter(14)).foregroundStyle(Color.tRed)
                            .padding(.top, 12)
                    }
                    if loading && agents.isEmpty && goWindows.isEmpty {
                        HStack {
                            Spacer()
                            ProgressView()
                            Spacer()
                        }
                        .padding(.vertical, 36)
                    } else if !loading && error == nil && agents.isEmpty && goWindows.isEmpty {
                        Text("No usage data yet.")
                            .font(.inter(15)).foregroundStyle(Color.text3)
                            .padding(.top, 20)
                    }
                    ForEach(agents, id: \.id) { a in
                        SectionLabel(model.agentName(a.id)).padding(.top, 16).padding(.bottom, 4)
                        ForEach(Array(a.windows.enumerated()), id: \.offset) { _, w in
                            let rawReset = w.resetsAt ?? 0
                            let resets: Date? = rawReset > 0 ? Date(timeIntervalSince1970: rawReset) : nil
                            let reset = resets.map { $0 < Date() } ?? false
                            meter(w.label, reset ? nil : w.usedPercentage, reset ? nil : resets, at: a.at)
                        }
                    }
                    if !goWindows.isEmpty {
                        SectionLabel("OpenCode Go").padding(.top, 16).padding(.bottom, 4)
                        ForEach(goWindows, id: \.label) { item in
                            meter(item.label, item.window.percent, item.window.resetsAt?.date, at: nil)
                        }
                    }
                }
                .padding(.horizontal, 20)
                .padding(.bottom, 24)
            }
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .task {
            loading = model.usage == nil
            await model.loadAgents()
            error = await model.loadUsage()
            loading = false
        }
    }

    /// A window's use; nil `pct` is a window that has reset since its last reading.
    private func meter(_ label: String, _ pct: Double?, _ resets: Date?, at: String?) -> some View {
        let stale = at.flatMap(\.date).map { Date().timeIntervalSince($0) > 6 * 3600 } ?? false
        return VStack(alignment: .leading, spacing: 7) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(label).font(.inter(15)).foregroundStyle(Color.text1)
                if let resets {
                    Text("Resets \(resets.formatted(.relative(presentation: .named)))").font(.inter(13)).foregroundStyle(Color.text4)
                }
                Spacer(minLength: 0)
                Text(pct.map { "\(Int($0.rounded()))%" } ?? "Reset")
                    .font(.inter(pct == nil ? 13 : 15, pct == nil ? .medium : .regular))
                    .monospacedDigit()
                    .foregroundStyle(pct == nil ? Color.text4 : Color.text2)
            }
            GeometryReader { g in
                ZStack(alignment: .leading) {
                    Capsule().fill(Color.ink(0.08))
                    Capsule().fill((pct ?? 0) >= 80 ? Color.tOrange : Color.text3)
                        .frame(width: g.size.width * min(max(pct ?? 0, 0), 100) / 100)
                }
            }
            .frame(height: 3)
            if stale, let at {
                Text("As of \(at.ago.lowercased())").font(.inter(13)).foregroundStyle(Color.text4)
            }
        }
        .opacity(pct == nil || stale ? 0.5 : 1)
        .padding(.vertical, 10)
        .accessibilityElement(children: .combine)
    }
}
