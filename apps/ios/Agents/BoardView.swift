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

    private let sections: [(String, [Status])] = [
        ("Needs you", [.blocked]),
        ("Awaiting instructions", [.awaiting]),
        ("Working", [.running]),
        ("Queued", [.queued]),
        ("Backlog", [.backlog]),
        ("Finished", [.done, .failed, .stopped]),
    ]

    private let groups: [(String, [Status])] = [
        ("Needs you", [.blocked]),
        ("Working", [.running]),
        ("Awaiting instructions", [.awaiting]),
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
                    ForEach(list ? groups : sections, id: \.0) { title, statuses in
                        let items = shown.filter { statuses.contains($0.status) }
                        if !items.isEmpty {
                            GroupHead(status: statuses[0], title: title, count: items.count) {
                                if title == "Finished" {
                                    Button("Hide all") { Task { _ = await model.run { try await $0.hideFinished(kind: list ? nil : "durable") } } }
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
                                        Button("Start") { Task { _ = await model.run { _ = try await $0.startTask(t.id) } } }.tint(.tIndigo)
                                        Button("Delete", role: .destructive) { Task { _ = await model.run { try await $0.deleteTask(t.id) } } }
                                    }
                                    if t.status.finished {
                                        Button("Hide") { Task { _ = await model.run { try await $0.hide(t.id, true) } } }.tint(.bg3)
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
                HStack(spacing: 4) {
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

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Usage", close: { dismiss() }) { EmptyView() }
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(agents, id: \.id) { a in
                        SectionLabel(model.agentName(a.id)).padding(.top, 16).padding(.bottom, 4)
                        ForEach(Array(a.windows.enumerated()), id: \.offset) { _, w in
                            let resets = Date(timeIntervalSince1970: w.resetsAt)
                            let reset = w.resetsAt > 0 && resets < Date()
                            meter(w.label, reset ? nil : w.usedPercentage, reset ? nil : resets, at: a.at)
                        }
                    }
                    if let g = model.usage?.go {
                        SectionLabel("OpenCode Go").padding(.top, 16).padding(.bottom, 4)
                        goMeter("5 hours", g.rolling)
                        goMeter("Week", g.weekly)
                        goMeter("Month", g.monthly)
                    }
                    Button { model.signOut() } label: {
                        HStack(spacing: 10) {
                            Image(systemName: "rectangle.portrait.and.arrow.right").font(.system(size: 14, weight: .medium))
                            Text("Sign out").font(.inter(15, .medium))
                            Spacer(minLength: 0)
                        }
                        .foregroundStyle(Color.text2)
                        .frame(height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.top, 20)
                }
                .padding(.horizontal, 20)
                .padding(.bottom, 24)
            }
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .task { await model.loadAgents() }
    }

    @ViewBuilder private func goMeter(_ label: String, _ w: Usage.GoWindow?) -> some View {
        if let w, (w.resetsAt.date ?? .distantFuture) > Date() {
            meter(label, w.percent, w.resetsAt.date, at: nil)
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
                Text(pct.map { "\(Int($0.rounded()))%" } ?? "–").font(.inter(15)).monospacedDigit().foregroundStyle(Color.text2)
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
