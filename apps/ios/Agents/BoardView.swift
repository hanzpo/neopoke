import SwiftUI

/// Durable (agent) tasks grouped by status, what needs Hanz first.
struct BoardView: View {
    @Environment(AppModel.self) private var model
    @State private var creating = false
    @State private var showUsage = false
    @State private var path: [Int] = []

    private let sections: [(String, [Status])] = [
        ("Needs you", [.blocked]),
        ("Awaiting instructions", [.awaiting]),
        ("Working", [.running]),
        ("Queued", [.queued]),
        ("Done", [.done, .failed, .stopped]),
    ]

    var body: some View {
        NavigationStack(path: $path) {
            List {
                if let e = model.error { Text(e).foregroundStyle(Color.gRed).listRowBackground(Color.surface) }
                // A header rather than a row: rows are clipped to the section's rounded
                // corners, which shaved the outer corners off the first and last card.
                Section {} header: {
                    StatsRow()
                        .textCase(nil)
                        .listRowInsets(EdgeInsets())
                }
                ForEach(sections, id: \.0) { title, statuses in
                    let items = model.durable.filter { statuses.contains($0.status) }
                    if !items.isEmpty {
                        Section {
                            ForEach(items.prefix(title == "Done" ? 30 : 200)) { t in
                                NavigationLink(value: t.id) { TaskRow(task: t) }
                                    .listRowBackground(Color.surface)
                                    .swipeActions {
                                        if t.status.finished {
                                            Button("Hide") { Task { _ = await model.run { try await $0.hide(t.id, true) } } }.tint(.surface3)
                                        }
                                    }
                            }
                        } header: {
                            HStack(spacing: 6) {
                                StatusIcon(status: statuses[0], size: 12)
                                Text(title)
                                Text("\(items.count)").foregroundStyle(Color.fg3)
                                if title == "Done" {
                                    Spacer()
                                    Button("Hide all") { Task { _ = await model.run { try await $0.hideFinished(kind: "durable") } } }
                                        .font(.caption)
                                }
                            }
                        }
                    }
                }
                if model.loaded && model.durable.isEmpty {
                    Text("No agent tasks yet. Ask neo for something hard, or start one with +.").foregroundStyle(Color.fg3)
                        .listRowBackground(Color.clear)
                }
            }
            .scrollContentBackground(.hidden)
            .background(Color.bg)
            // Tasks glide between sections as their status changes instead of jumping.
            .animation(.smooth(duration: 0.4), value: model.durable.map { "\($0.id)\($0.status.rawValue)" })
            .navigationTitle("Board")
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            // A tapped "needs you" notification opens its task.
            .onChange(of: model.openTask, initial: true) {
                guard let id = model.openTask else { return }
                model.openTask = nil
                #if DEBUG
                // Simulator testing: `-pushAfter 2` opens `-task` 2s after launch, as a tap would.
                let after = UserDefaults.standard.double(forKey: "pushAfter")
                if after > 0 {
                    Task { try? await Task.sleep(for: .seconds(after)); path = [id] }
                    return
                }
                #endif
                path = [id]
            }
            .refreshable { await model.refresh() }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button { showUsage = true } label: { Image(systemName: "gauge.with.dots.needle.33percent") }
                        .accessibilityLabel("Usage")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button { creating = true } label: { Image(systemName: "plus") }.accessibilityLabel("New task")
                }
            }
            .sheet(isPresented: $creating) { NewTaskView() }
            .sheet(isPresented: $showUsage) { UsageView().presentationDetents([.medium]) }
        }
        .tabBarHiddenWhenPushed(!path.isEmpty)
    }
}

struct StatsRow: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let t = model.tasks
        let day = Date().addingTimeInterval(-86400)
        HStack(spacing: 8) {
            stat("Needs you", t.filter { $0.status == .blocked }.count, warn: true)
            stat("Working", t.filter { $0.status == .running }.count)
            stat("Awaiting", t.filter { $0.status == .awaiting }.count)
            stat("Done today", t.filter { $0.status == .done && ($0.finishedAt?.date ?? .distantPast) > day }.count)
        }
        .padding(.vertical, 4)
    }

    private func stat(_ label: String, _ n: Int, warn: Bool = false) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label).font(.caption2).foregroundStyle(Color.fg2).lineLimit(1).minimumScaleFactor(0.8)
            Text("\(n)").font(.title3.weight(.semibold).monospacedDigit()).foregroundStyle(warn && n > 0 ? Color.gYellow : Color.fgStrong)
                .contentTransition(.numericText(value: Double(n)))
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(10)
        .background(warn && n > 0 ? Color.gYellow.opacity(0.1) : Color.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay {
            if warn && n > 0 && !reduceMotion {
                // Something is waiting on Hanz: the border breathes until it's answered.
                RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(Color.gYellow)
                    .phaseAnimator([0.3, 0.75]) { v, o in v.opacity(o) } animation: { _ in .easeInOut(duration: 1.3) }
            } else {
                RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(warn && n > 0 ? Color.gYellow.opacity(0.45) : Color.white.opacity(0.05))
            }
        }
        .animation(.snappy, value: n)
    }
}

struct TaskRow: View {
    let task: AgentTask

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                StatusIcon(status: task.status)
                Text("#\(task.id)").font(.caption.weight(.semibold)).foregroundStyle(Color.fg3)
                if task.status == .failed { Text("Failed").font(.caption2.weight(.semibold)).foregroundStyle(Color.gRed) }
                Spacer()
                Text((task.finishedAt ?? task.startedAt ?? task.createdAt).ago).font(.caption).foregroundStyle(Color.fg3)
            }
            Text(task.heading).font(.subheadline.weight(.medium)).foregroundStyle(Color.fgStrong).lineLimit(3)
            if task.status == .blocked, let q = task.question {
                Text(q).font(.footnote).foregroundStyle(Color.fgStrong).lineLimit(3)
                    .padding(8).frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.gYellow.opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
            } else if task.status == .awaiting, let r = task.result {
                Text(r).font(.footnote).foregroundStyle(Color.fg2).lineLimit(2)
            } else if task.status == .running, let p = task.progress {
                Text(p).font(.footnote).foregroundStyle(Color.fg2).lineLimit(1)
            }
            if task.durable {
                HStack(spacing: 6) {
                    Chip(text: task.onMac ? "Mac" : "EC2", icon: task.onMac ? "laptopcomputer" : "cloud")
                    if let pr = task.pr { PRChip(pr: pr) }
                    if let folder = task.folder { Chip(text: folder) }
                }
            }
        }
        .padding(.vertical, 4)
    }
}

struct UsageView: View {
    @Environment(AppModel.self) private var model

    private var agents: [Usage.Agent] {
        let order = model.agents.map(\.id)
        return (model.usage?.agents ?? []).filter { !$0.windows.isEmpty }.sorted {
            (order.firstIndex(of: $0.id) ?? .max, $0.id) < (order.firstIndex(of: $1.id) ?? .max, $1.id)
        }
    }

    var body: some View {
        NavigationStack {
            List {
                if agents.isEmpty {
                    Section("Agents") {
                        Text("Shows up once an agent reports its limits.").foregroundStyle(Color.fg3)
                    }
                }
                ForEach(agents, id: \.id) { a in
                    Section(model.agentName(a.id)) {
                        ForEach(Array(a.windows.enumerated()), id: \.offset) { _, w in
                            meter(w.label, w.usedPercentage, Date(timeIntervalSince1970: w.resetsAt))
                        }
                    }
                }
                if let g = model.usage?.go {
                    Section("OpenCode Go") {
                        meter("5 hours", g.rolling?.percent, g.rolling?.resetsAt.date)
                        meter("Week", g.weekly?.percent, g.weekly?.resetsAt.date)
                        meter("Month", g.monthly?.percent, g.monthly?.resetsAt.date)
                    }
                }
                Section {
                    Button("Sign out", role: .destructive) { model.signOut() }
                }
            }
            .task { await model.loadAgents() }
            .navigationTitle("Usage")
            .navigationBarTitleDisplayMode(.inline)
        }
    }

    @ViewBuilder private func meter(_ label: String, _ pct: Double?, _ resets: Date?) -> some View {
        if let pct {
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text(label)
                    Spacer()
                    Text("\(Int(pct.rounded()))%").monospacedDigit().foregroundStyle(Color.fgStrong)
                }
                ProgressView(value: min(pct, 100), total: 100).tint(pct >= 80 ? Color.gOrange : Color.gGreen)
                if let resets { Text("Resets \(resets.formatted(.relative(presentation: .named)))").font(.caption).foregroundStyle(Color.fg3) }
            }
        }
    }
}
