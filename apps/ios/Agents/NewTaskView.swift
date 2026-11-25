import SwiftUI

struct NewTaskView: View {
    var initialRepo: String? = nil
    var initialBacklog: Bool = false

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var goal = ""
    @State private var kind = "auto"
    @State private var host = "ec2"
    @State private var agent: String?
    @State private var repo = ""
    @State private var cwd = ""
    @State private var mainCheckout = false
    @State private var pickingRepo = false
    @State private var error: String?
    @State private var busy = false
    @FocusState private var focused: Bool

    private let kinds = [("auto", "Let Jev decide", "sparkles"), ("ephemeral", "Quick job", "bolt"), ("durable", "Agent", "terminal")]

    private var ready: Bool { !busy && !goal.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
    private var place: Host { Host.all.first { $0.id == host } ?? Host.all[0] }
    private var repoLabel: String {
        if repo.isEmpty { return "Repo" }
        return repo.split(separator: "/").last.map(String.init) ?? repo
    }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: initialBacklog ? "New backlog task" : "New task", mark: true, close: { dismiss() }) {
                HStack(spacing: 8) {
                    Button { start(backlog: !initialBacklog) } label: {
                        Text(initialBacklog ? "Start" : "Backlog")
                            .font(.inter(13, .medium))
                            .foregroundStyle(ready ? Color.text1 : Color.text4)
                            .padding(.horizontal, 12)
                            .frame(height: 36)
                            .background(Color.pop, in: Capsule())
                            .overlay(Capsule().strokeBorder(Color.line2))
                    }
                    .buttonStyle(.plain)
                    .disabled(!ready)
                    Button { start(backlog: initialBacklog) } label: {
                        Image(systemName: initialBacklog ? "tray.and.arrow.down" : "arrow.up")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(ready ? Color.white : Color.text4)
                            .frame(width: 40, height: 40)
                            .background(ready ? Color.tIndigo : Color.pop, in: Circle())
                            .overlay(Circle().strokeBorder(ready ? Color.clear : Color.line2))
                    }
                    .buttonStyle(.plain)
                    .disabled(!ready)
                    .accessibilityLabel(initialBacklog ? "Add to backlog" : "Start")
                }
            }
            ScrollView {
                TextField("", text: $goal, prompt: Text("What should get done?").foregroundStyle(Color.text4), axis: .vertical)
                    .font(.inter(20, .medium))
                    .foregroundStyle(Color.text1)
                    .lineSpacing(3)
                    .focused($focused)
                    .padding(.horizontal, 20)
                    .padding(.top, 8)
            }
            .scrollDismissesKeyboard(.interactively)
            if let error {
                FormError(error)
                    .padding(.horizontal, 20).padding(.bottom, 8)
            }
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    Menu {
                        Picker("Run as", selection: $kind) {
                            ForEach(kinds, id: \.0) { Label($0.1, systemImage: $0.2).tag($0.0) }
                        }
                    } label: {
                        option(kinds.first { $0.0 == kind }?.1 ?? "", icon: kinds.first { $0.0 == kind }?.2 ?? "sparkles")
                    }
                    .accessibilityLabel("Run as")
                    if (kind == "durable" || !repo.isEmpty) && !model.agents.isEmpty {
                        Menu {
                            Picker("Agent", selection: $agent) {
                                ForEach(model.agents) { Text($0.name).tag(Optional($0.id)) }
                            }
                        } label: {
                            option(agent.map(model.agentName) ?? "Agent", icon: "cpu")
                        }
                        .accessibilityLabel("Agent")
                    }
                    if kind != "ephemeral" {
                        Menu {
                            Picker("Host", selection: $host) {
                                ForEach(Host.all) { Label($0.name, systemImage: $0.icon).tag($0.id) }
                            }
                        } label: {
                            option(place.name, icon: place.icon)
                        }
                        .accessibilityLabel("Host")
                        Button { pickingRepo = true } label: {
                            option(repoLabel, icon: "folder")
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Repository")
                        if !repo.isEmpty {
                            Button { mainCheckout.toggle() } label: {
                                option(mainCheckout ? "Main checkout" : "Auto worktree", icon: "arrow.triangle.branch")
                            }
                            .buttonStyle(.plain)
                        } else {
                            HStack(spacing: 6) {
                                Image(systemName: "folder").font(.system(size: 13, weight: .medium)).foregroundStyle(Color.text3)
                                TextField("", text: $cwd, prompt: Text(place.root).foregroundStyle(Color.text4))
                                    .font(.mono(13))
                                    .foregroundStyle(Color.text2)
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                    .frame(minWidth: 150)
                                    .fixedSize(horizontal: true, vertical: false)
                                    .accessibilityLabel("Folder")
                            }
                            .padding(.horizontal, 12)
                            .frame(height: 36)
                            .background(Color.ink(0.06), in: Capsule())
                            .overlay(Capsule().strokeBorder(Color.line))
                        }
                    }
                }
                .padding(.horizontal, 16)
            }
            .padding(.vertical, 12)
            .animation(.snappy(duration: 0.2), value: kind)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .sheet(isPresented: $pickingRepo) {
            RepoPickerSheet(projects: model.projects.filter { !$0.archived }, selected: repo) { picked in
                applyRepo(picked)
            }
        }
        .onAppear {
            focused = true
            if let r = initialRepo, !r.isEmpty {
                repo = r
                kind = "durable"
            }
        }
        .task {
            await model.loadAgents()
            await model.loadProjects()
            if agent == nil { agent = defaultAgentId }
            if !repo.isEmpty, let p = model.projects.first(where: { $0.fullName.lowercased() == repo.lowercased() }) {
                applyRepo(p)
            }
        }
    }

    private var defaultAgentId: String? {
        model.agents.first { $0.default }?.id ?? model.agents.first?.id
    }

    private func applyRepo(_ p: Project?) {
        if let p {
            repo = p.fullName
            cwd = ""
            kind = "durable"
            host = p.defaultHost.isEmpty ? "ec2" : p.defaultHost
            agent = p.defaultAgent.isEmpty ? defaultAgentId : p.defaultAgent
        } else {
            repo = ""
            mainCheckout = false
            host = "ec2"
            agent = defaultAgentId
        }
    }

    private func option(_ text: String, icon: String) -> some View {
        HStack(spacing: 6) {
            Image(systemName: icon).font(.system(size: 13, weight: .medium)).foregroundStyle(Color.text3)
            Text(text).font(.inter(15, .medium)).foregroundStyle(Color.text2).lineLimit(1)
        }
        .padding(.horizontal, 12)
        .frame(height: 36)
        .background(Color.ink(0.06), in: Capsule())
        .overlay(Capsule().strokeBorder(Color.line))
        .contentShape(Capsule())
    }

    private func start(backlog: Bool) {
        busy = true
        error = nil
        Task {
            let err = await model.run { api in
                _ = try await api.create(
                    goal: goal.trimmingCharacters(in: .whitespacesAndNewlines),
                    kind: (backlog || !repo.isEmpty) ? "durable" : (kind == "auto" ? nil : kind),
                    host: host,
                    cwd: repo.isEmpty && !cwd.isEmpty ? cwd : nil,
                    agent: (kind == "durable" || backlog || !repo.isEmpty) ? agent : nil,
                    repo: repo.isEmpty ? nil : repo,
                    backlog: backlog,
                    mainCheckout: !repo.isEmpty && mainCheckout
                )
            }
            busy = false
            if let err {
                error = err
            } else {
                if backlog { model.show("Added to backlog") }
                dismiss()
            }
        }
    }
}

private struct RepoPickerSheet: View {
    let projects: [Project]
    let selected: String
    let pick: (Project?) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private var filtered: [Project] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return projects }
        return projects.filter { "\($0.fullName) \($0.description)".lowercased().contains(q) }
    }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Repository", close: { dismiss() }) { EmptyView() }
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                TextField("", text: $query, prompt: Text("Search all repos").foregroundStyle(Color.text4))
                    .font(.inter(15)).foregroundStyle(Color.text1)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                if !query.isEmpty {
                    Button { query = "" } label: { Image(systemName: "xmark.circle.fill").foregroundStyle(Color.text4) }
                        .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 12)
            .frame(height: 40)
            .background(Color.bg2, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
            .padding(.horizontal, 20)
            .padding(.bottom, 8)
            List {
                Button {
                    pick(nil)
                    dismiss()
                } label: {
                    HStack(spacing: 12) {
                        Image(systemName: "folder").font(.system(size: 14)).foregroundStyle(Color.text3).frame(width: 20)
                        Text("No repo (custom folder)").font(.inter(15, .medium)).foregroundStyle(Color.text1)
                        Spacer(minLength: 0)
                        if selected.isEmpty {
                            Image(systemName: "checkmark").font(.system(size: 13, weight: .semibold)).foregroundStyle(Color.accent)
                        }
                    }
                    .frame(height: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .listRowInsets(EdgeInsets(top: 0, leading: 20, bottom: 0, trailing: 20))
                .listRowSeparator(.hidden)
                .listRowBackground(Color.bg1)

                ForEach(filtered) { p in
                    Button {
                        pick(p)
                        dismiss()
                    } label: {
                        HStack(spacing: 12) {
                            Image(systemName: p.private ? "lock.fill" : "folder.fill")
                                .font(.system(size: 14)).foregroundStyle(Color.text3).frame(width: 20)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(p.name).font(.inter(15, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                                if !p.description.isEmpty {
                                    Text(p.description).font(.inter(13)).foregroundStyle(Color.text3).lineLimit(1)
                                }
                            }
                            Spacer(minLength: 8)
                            if selected.lowercased() == p.fullName.lowercased() {
                                Image(systemName: "checkmark").font(.system(size: 13, weight: .semibold)).foregroundStyle(Color.accent)
                            }
                        }
                        .padding(.vertical, 6)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .listRowInsets(EdgeInsets(top: 2, leading: 20, bottom: 2, trailing: 20))
                    .listRowSeparator(.hidden)
                    .listRowBackground(Color.bg1)
                }
            }
            .listStyle(.plain)
            .scrollContentBackground(.hidden)
            .scrollDismissesKeyboard(.interactively)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.medium, .large])
    }
}
