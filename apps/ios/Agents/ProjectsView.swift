import SwiftUI

/// GitHub project index: active repos with work in flight, searchable catalog, repo creation,
/// PR actions and per-repo backlogs.
struct ProjectsView: View {
    @Environment(AppModel.self) private var model
    @State private var tab = "Active"
    @State private var query = ""
    @State private var syncing = false
    @State private var creating = false
    @State private var error: String?

    private var durable: [AgentTask] { model.tasks.filter(\.durable) }

    private func tasks(for p: Project) -> [AgentTask] {
        durable.filter { t in
            if let r = t.repo, !r.isEmpty { return r.lowercased() == p.fullName.lowercased() }
            if let f = t.folder { return f.lowercased() == p.name.lowercased() }
            return false
        }
    }

    private func isActive(_ p: Project) -> Bool {
        if p.archived { return false }
        let mine = tasks(for: p)
        return p.pinned || !p.openPrs.isEmpty || mine.contains { !$0.status.finished }
    }

    private var shown: [Project] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let base = (tab == "Active" && q.isEmpty) ? model.projects.filter(isActive) : model.projects.filter { !$0.archived || !q.isEmpty }
        if q.isEmpty { return base }
        return base.filter { "\($0.fullName) \($0.description) \($0.homepage)".lowercased().contains(q) }
    }

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.projectsPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Projects") {
                    HStack(spacing: 8) {
                        HeaderButtons {
                            Button {
                                guard !syncing else { return }
                                syncing = true
                                Task {
                                    let err = await model.syncProjects()
                                    error = err
                                    syncing = false
                                    model.show(err ?? "Synced projects")
                                }
                            } label: {
                                if syncing {
                                    ProgressView().controlSize(.small).frame(width: 44, height: 44)
                                } else {
                                    HeaderIcon(name: "arrow.clockwise")
                                }
                            }
                            .disabled(syncing)
                            .accessibilityLabel(syncing ? "Syncing projects" : "Sync")
                        }
                        RoundButton(icon: "plus", label: "New repo") { creating = true }
                    }
                }
                HStack(spacing: 8) {
                    FilterPills(items: ["Active", "All"], selection: $tab)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 16)
                .padding(.top, -4)
                .padding(.bottom, 6)

                HStack(spacing: 8) {
                    Image(systemName: "magnifyingglass").font(.system(size: 13)).foregroundStyle(Color.text4)
                    TextField("", text: $query, prompt: Text("Search repos").foregroundStyle(Color.text4))
                        .font(.inter(15))
                        .foregroundStyle(Color.text1)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    if !query.isEmpty {
                        Button { query = "" } label: {
                            Image(systemName: "xmark.circle.fill").font(.system(size: 14)).foregroundStyle(Color.text4)
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 12)
                .frame(height: 36)
                .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
                .padding(.horizontal, 16)
                .padding(.bottom, 8)

                List {
                    if let error {
                        ErrorRow(error)
                    }
                    if shown.isEmpty {
                        Text(query.isEmpty ? (tab == "Active" ? "No active projects yet." : "No projects synced yet.") : "No matching repos")
                            .font(.inter(14)).foregroundStyle(Color.text4)
                            .plainRow(top: 20, bottom: 20, horizontal: 20)
                    }
                    ForEach(shown) { p in
                        let mine = tasks(for: p)
                        let live = mine.filter { $0.status.live || $0.status == .awaiting }.count
                        let backlog = mine.filter { $0.status == .backlog }.count
                        Button { model.projectsPath.append(.repo(p.fullName)) } label: {
                            HStack(spacing: 12) {
                                Image(systemName: p.private ? "lock.fill" : "folder.fill")
                                    .font(.system(size: 14)).foregroundStyle(Color.text3)
                                    .frame(width: 20)
                                VStack(alignment: .leading, spacing: 3) {
                                    HStack(spacing: 6) {
                                        Text(p.name).font(.inter(15, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                                        if p.pinned {
                                            Image(systemName: "pin.fill").font(.system(size: 10)).foregroundStyle(Color.text3)
                                        }
                                        if !p.ciStatus.isEmpty {
                                            Circle()
                                                .fill(p.ciStatus == "passing" ? Color.tGreen : p.ciStatus == "failing" ? Color.tRed : Color.tYellow)
                                                .frame(width: 6, height: 6)
                                        }
                                    }
                                    if !p.description.isEmpty {
                                        Text(p.description).font(.inter(13)).foregroundStyle(Color.text3).lineLimit(1)
                                    }
                                }
                                Spacer(minLength: 8)
                                HStack(spacing: 4) {
                                    if live > 0 { Pill(text: "\(live)") { PillDot(color: .tYellow) } }
                                    if !p.openPrs.isEmpty {
                                        Pill(text: "\(p.openPrs.count) PR\(p.openPrs.count == 1 ? "" : "s")") { EmptyView() }
                                    }
                                    if backlog > 0 { Pill(text: "\(backlog)") { StatusIcon(status: .backlog, size: 10) } }
                                }
                            }
                            .padding(.vertical, 6)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .plainRow(top: 4, bottom: 4, horizontal: 20)
                        .swipeActions {
                            Button(p.pinned ? "Unpin" : "Pin") {
                                Task {
                                    let err = await model.run(refreshTasks: false) { _ = try await $0.updateProject(p.fullName, pinned: !p.pinned) }
                                    await model.loadProjects()
                                    if let err { model.show(err) }
                                }
                            }
                            .tint(.tIndigo)
                        }
                    }
                }
                .plainList()
                .scrollDismissesKeyboard(.interactively)
                .refreshable {
                    let err = await model.syncProjects()
                    error = err
                    if let err { model.show(err) }
                }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: ProjectRoute.self) { route in
                switch route {
                case .repo(let fullName): ProjectDetailView(fullName: fullName)
                case .task(let id): TaskDetailView(id: id)
                }
            }
            .sheet(isPresented: $creating) { NewRepoSheet() }
            .task(id: model.projectsEpoch) { await model.loadProjects() }
        }
    }
}

struct ProjectDetailView: View {
    let fullName: String
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @State private var draft = ""
    @State private var busy = false
    @State private var newTaskSheet = false
    @State private var showDone = false
    @State private var prBusy: Int?
    @State private var confirmPR: PendingPRAction?
    @State private var deletingBacklog: AgentTask?

    private struct PendingPRAction {
        let pr: ProjectPR
        let action: String // "merge" or "close"
    }

    private var project: Project? {
        model.projects.first { $0.fullName.lowercased() == fullName.lowercased() }
    }

    private var mine: [AgentTask] {
        guard let p = project else { return [] }
        return model.tasks.filter { t in
            guard t.durable else { return false }
            if let r = t.repo, !r.isEmpty { return r.lowercased() == p.fullName.lowercased() }
            return t.folder?.lowercased() == p.name.lowercased()
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            PageHeader {
                if let p = project {
                    HeaderButtons {
                        Button {
                            Task {
                                let err = await model.run(refreshTasks: false) { _ = try await $0.updateProject(p.fullName, pinned: !p.pinned) }
                                await model.loadProjects()
                                if let err { model.show(err) }
                            }
                        } label: {
                            HeaderIcon(name: p.pinned ? "pin.fill" : "pin")
                        }
                        .accessibilityLabel(p.pinned ? "Unpin" : "Pin")
                        Button { newTaskSheet = true } label: { HeaderIcon(name: "plus") }
                            .accessibilityLabel("New task")
                        Menu {
                            if let url = p.githubURL { Link(destination: url) { Label("Open on GitHub", systemImage: "safari") } }
                            if let home = p.homepageURL { Link(destination: home) { Label("Open homepage", systemImage: "globe") } }
                            Menu("Default host: \(p.defaultHost.isEmpty ? "Auto" : p.defaultHost.uppercased())") {
                                Button("Auto (EC2)") { setDefault(host: "") }
                                ForEach(Host.all) { h in Button(h.name) { setDefault(host: h.id) } }
                            }
                            Menu("Default agent: \(p.defaultAgent.isEmpty ? "Default" : model.agentName(p.defaultAgent))") {
                                Button("Default") { setDefault(agent: "") }
                                ForEach(model.agents) { a in Button(a.name) { setDefault(agent: a.id) } }
                            }
                            Button("Refresh from GitHub", systemImage: "arrow.clockwise") {
                                Task {
                                    let err = await model.run(refreshTasks: false) { _ = try await $0.refreshProject(p.fullName) }
                                    await model.loadProjects()
                                    model.show(err ?? "Refreshed \(p.name)")
                                }
                            }
                        } label: {
                            HeaderIcon(name: "ellipsis")
                        }
                        .accessibilityLabel("More")
                    }
                }
            }
            if let p = project {
                let live = mine.filter { $0.status.live || $0.status == .awaiting }
                let backlog = mine.filter { $0.status == .backlog }
                let done = mine.filter { $0.status.finished }
                List {
                    VStack(alignment: .leading, spacing: 6) {
                        Text(p.name).font(.inter(22, .semibold)).tracking(-0.3).foregroundStyle(Color.text1)
                        if !p.description.isEmpty {
                            Text(p.description).font(.inter(14)).foregroundStyle(Color.text3)
                        }
                        FlowLayout(spacing: 6) {
                            Pill(text: p.defaultBranch, mono: true) { Image(systemName: "arrow.triangle.branch").font(.system(size: 10)) }
                            ForEach(p.hosts, id: \.self) { h in
                                let place = Host.all.first { $0.id == h }
                                Pill(text: place?.name ?? h) { PillIcon(name: place?.icon ?? "server.rack") }
                            }
                        }
                        .padding(.top, 2)
                    }
                    .plainRow(top: 4, bottom: 12, horizontal: 20)

                    if !live.isEmpty {
                        SectionLabel("Active agents").plainRow(top: 10, bottom: 4, horizontal: 20)
                        ForEach(live) { t in
                            NavigationLink(value: ProjectRoute.task(t.id)) { TaskCard(task: t) }
                                .buttonStyle(.plain)
                                .plainRow(top: 4, bottom: 4)
                        }
                    }

                    if !p.openPrs.isEmpty {
                        SectionLabel("Open pull requests").plainRow(top: 12, bottom: 4, horizontal: 20)
                        ForEach(p.openPrs) { pr in
                            HStack(spacing: 10) {
                                Button {
                                    if let url = URL(string: pr.url) { openURL(url) }
                                } label: {
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text("#\(pr.number) \(pr.title)").font(.inter(15, .medium)).foregroundStyle(Color.text1).lineLimit(2).multilineTextAlignment(.leading)
                                        HStack(spacing: 6) {
                                            if pr.state == "draft" {
                                                Text("Draft")
                                                    .font(.inter(11, .medium))
                                                    .foregroundStyle(Color.text3)
                                                    .padding(.horizontal, 6)
                                                    .padding(.vertical, 2)
                                                    .background(Color.ink(0.08), in: Capsule())
                                            }
                                            if let checks = pr.checks {
                                                prCheckBadge(checks)
                                            }
                                            if let b = pr.branch {
                                                Text(b).font(.mono(12)).foregroundStyle(Color.text3).lineLimit(1)
                                            }
                                        }
                                    }
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                                Button(prBusy == pr.number ? "…" : "Merge") {
                                    confirmPR = PendingPRAction(pr: pr, action: "merge")
                                }
                                .buttonStyle(.bordered)
                                .font(.inter(13, .medium))
                                .disabled(prBusy != nil || pr.state == "draft")
                            }
                            .padding(.vertical, 6)
                            .plainRow(top: 4, bottom: 4, horizontal: 20)
                            .swipeActions {
                                Button("Close", role: .destructive) {
                                    confirmPR = PendingPRAction(pr: pr, action: "close")
                                }
                                .disabled(prBusy != nil)
                            }
                        }
                    }

                    SectionLabel("Backlog").plainRow(top: 12, bottom: 4, horizontal: 20)
                    HStack(spacing: 8) {
                        TextField("", text: $draft, prompt: Text("Add backlog task for \(p.name)…").foregroundStyle(Color.text4))
                            .font(.inter(15))
                            .foregroundStyle(Color.text1)
                            .submitLabel(.done)
                            .onSubmit { addBacklog(p) }
                        Button("Add") { addBacklog(p) }
                            .buttonStyle(.bordered)
                            .font(.inter(13, .medium))
                            .disabled(busy || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                    .plainRow(top: 4, bottom: 8, horizontal: 20)

                    ForEach(backlog) { t in
                        HStack(spacing: 10) {
                            NavigationLink(value: ProjectRoute.task(t.id)) {
                                HStack(spacing: 10) {
                                    StatusIcon(status: .backlog, size: 15)
                                    Text(t.heading).font(.inter(15)).foregroundStyle(Color.text1).lineLimit(2)
                                    Spacer(minLength: 4)
                                }
                            }
                            .buttonStyle(.plain)
                            Button {
                                Task {
                                    let err = await model.run { _ = try await $0.startTask(t.id) }
                                    model.show(err ?? "Started #\(t.id)")
                                }
                            } label: {
                                Image(systemName: "play.fill").font(.system(size: 12))
                                    .frame(width: 30, height: 30)
                                    .background(Color.ink(0.08), in: Circle())
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel("Start agent")
                        }
                        .padding(.vertical, 4)
                        .plainRow(top: 4, bottom: 4, horizontal: 20)
                        .swipeActions {
                            Button("Delete", role: .destructive) { deletingBacklog = t }
                        }
                    }

                    if !done.isEmpty {
                        Button { showDone.toggle() } label: {
                            HStack {
                                SectionLabel("Recent finished (\(done.count))")
                                Spacer()
                                Text(showDone ? "Hide" : "Show").font(.inter(13)).foregroundStyle(Color.text3)
                            }
                        }
                        .buttonStyle(.plain)
                        .plainRow(top: 12, bottom: 4, horizontal: 20)
                        if showDone {
                            ForEach(done.prefix(15)) { t in
                                NavigationLink(value: ProjectRoute.task(t.id)) {
                                    HStack(spacing: 10) {
                                        StatusIcon(status: t.status, size: 14)
                                        Text(t.heading).font(.inter(14)).foregroundStyle(Color.text2).lineLimit(1)
                                        Spacer()
                                        Text((t.finishedAt ?? t.createdAt).ago).font(.inter(12)).foregroundStyle(Color.text4)
                                    }
                                    .padding(.vertical, 4)
                                }
                                .buttonStyle(.plain)
                                .plainRow(top: 4, bottom: 4, horizontal: 20)
                            }
                        }
                    }
                }
                .plainList()
                .scrollDismissesKeyboard(.interactively)
                .refreshable {
                    let err = await model.run(refreshTasks: false) { _ = try await $0.refreshProject(p.fullName) }
                    await model.loadProjects()
                    await model.refresh()
                    if let err { model.show(err) }
                }
            } else {
                Text("Project not found").font(.inter(15)).foregroundStyle(Color.text3)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .background(Color.bg)
        .toolbar(.hidden, for: .navigationBar)
        .task { await model.loadAgents() }
        .sheet(isPresented: $newTaskSheet) {
            NewTaskView(initialRepo: project?.fullName)
        }
        .confirmationDialog(
            confirmPR.map { $0.action == "merge" ? "Squash and merge PR #\($0.pr.number)?" : "Close PR #\($0.pr.number) without merging?" } ?? "",
            isPresented: Binding(get: { confirmPR != nil }, set: { if !$0 { confirmPR = nil } }),
            titleVisibility: .visible
        ) {
            if let pending = confirmPR, let p = project {
                Button(pending.action == "merge" ? "Merge PR" : "Close PR", role: pending.action == "close" ? .destructive : nil) {
                    confirmPR = nil
                    runPRAction(p, pending)
                }
            }
        }
        .confirmationDialog(
            deletingBacklog.map { "Delete backlog task #\($0.id)?" } ?? "",
            isPresented: Binding(get: { deletingBacklog != nil }, set: { if !$0 { deletingBacklog = nil } }),
            titleVisibility: .visible
        ) {
            Button("Delete", role: .destructive) {
                guard let t = deletingBacklog else { return }
                deletingBacklog = nil
                Task {
                    let err = await model.run { try await $0.deleteTask(t.id) }
                    model.show(err ?? "Deleted #\(t.id)")
                }
            }
        }
    }

    @ViewBuilder private func prCheckBadge(_ checks: String) -> some View {
        switch checks {
        case "passing":
            Label("Passing", systemImage: "checkmark.circle.fill").font(.inter(11, .medium)).foregroundStyle(Color.tGreen).labelStyle(.iconOnly)
        case "failing":
            Label("Failing", systemImage: "xmark.circle.fill").font(.inter(11, .medium)).foregroundStyle(Color.tRed).labelStyle(.iconOnly)
        case "pending":
            Label("Pending", systemImage: "clock.fill").font(.inter(11, .medium)).foregroundStyle(Color.tYellow).labelStyle(.iconOnly)
        default:
            EmptyView()
        }
    }

    private func runPRAction(_ p: Project, _ pending: PendingPRAction) {
        guard prBusy == nil else { return }
        prBusy = pending.pr.number
        Task {
            let err = await model.run(refreshTasks: false) { api in
                if pending.action == "merge" {
                    _ = try await api.mergePR(p.fullName, number: pending.pr.number)
                } else {
                    _ = try await api.closePR(p.fullName, number: pending.pr.number)
                }
            }
            await model.loadProjects()
            prBusy = nil
            model.show(err ?? (pending.action == "merge" ? "Merged #\(pending.pr.number)" : "Closed #\(pending.pr.number)"))
        }
    }

    private func setDefault(host: String? = nil, agent: String? = nil) {
        guard let p = project else { return }
        Task {
            let err = await model.run(refreshTasks: false) { _ = try await $0.updateProject(p.fullName, defaultHost: host, defaultAgent: agent) }
            await model.loadProjects()
            if let err { model.show(err) }
        }
    }

    private func addBacklog(_ p: Project) {
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !busy else { return }
        busy = true
        Task {
            let err = await model.run {
                _ = try await $0.create(goal: text, kind: "durable", host: p.defaultHost.isEmpty ? "ec2" : p.defaultHost, cwd: nil, agent: p.defaultAgent.isEmpty ? nil : p.defaultAgent, repo: p.fullName, backlog: true)
            }
            busy = false
            if let err {
                model.show(err)
            } else {
                draft = ""
                model.show("Added to backlog")
            }
        }
    }
}

struct NewRepoSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var desc = ""
    @State private var isPrivate = true
    @State private var host = "ec2"
    @State private var goal = ""
    @State private var backlog = false
    @State private var busy = false
    @State private var error: String?

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "New repository", close: { dismiss() }) {
                Button("Create") { submit() }
                    .font(.inter(15, .semibold))
                    .foregroundStyle(name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || busy ? Color.text4 : Color.link)
                    .disabled(name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || busy)
            }
            Form {
                if let error { FormError(error) }
                Section("Repository") {
                    TextField("Name (e.g. my-app)", text: $name)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextField("Description (optional)", text: $desc)
                    Toggle("Private", isOn: $isPrivate)
                    Picker("Default host", selection: $host) {
                        ForEach(Host.all) { Text($0.name).tag($0.id) }
                    }
                }
                Section("First task (optional)") {
                    TextField("Describe an initial agent task", text: $goal, axis: .vertical)
                        .lineLimit(3...6)
                    if !goal.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        Toggle("Save to backlog instead of starting", isOn: $backlog)
                    }
                }
            }
            .scrollContentBackground(.hidden)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
    }

    private func submit() {
        let n = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !n.isEmpty, !busy else { return }
        busy = true
        error = nil
        Task {
            guard let api = model.api else {
                busy = false
                error = "Signed out"
                return
            }
            do {
                let res = try await api.createProject(
                    name: n,
                    description: desc.trimmingCharacters(in: .whitespacesAndNewlines),
                    isPrivate: isPrivate,
                    defaultHost: host,
                    goal: goal.trimmingCharacters(in: .whitespacesAndNewlines),
                    backlog: backlog
                )
                await model.loadProjects()
                if res.task != nil { await model.refresh() }
                busy = false
                if let taskErr = res.taskError, !taskErr.isEmpty {
                    model.show(taskErr)
                }
                dismiss()
                if let createdTask = res.task {
                    model.projectsPath = [.repo(res.project.fullName), .task(createdTask.id)]
                } else {
                    model.projectsPath = [.repo(res.project.fullName)]
                }
            } catch {
                busy = false
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
        }
    }
}
