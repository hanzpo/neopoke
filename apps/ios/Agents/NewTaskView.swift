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
                    Button { start(backlog: true) } label: {
                        Text("Backlog")
                            .font(.inter(13, .medium))
                            .foregroundStyle(ready ? Color.text1 : Color.text4)
                            .padding(.horizontal, 12)
                            .frame(height: 36)
                            .background(Color.pop, in: Capsule())
                            .overlay(Capsule().strokeBorder(Color.line2))
                    }
                    .buttonStyle(.plain)
                    .disabled(!ready)
                    Button { start(backlog: false) } label: {
                        Image(systemName: "arrow.up")
                            .font(.system(size: 16, weight: .semibold))
                            .foregroundStyle(ready ? Color.white : Color.text4)
                            .frame(width: 40, height: 40)
                            .background(ready ? Color.tIndigo : Color.pop, in: Circle())
                            .overlay(Circle().strokeBorder(ready ? Color.clear : Color.line2))
                    }
                    .buttonStyle(.plain)
                    .disabled(!ready)
                    .accessibilityLabel("Start")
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
                        Menu {
                            Button("No repo (custom folder)") {
                                repo = ""
                                mainCheckout = false
                            }
                            ForEach(model.projects.filter { !$0.archived }.prefix(40)) { p in
                                Button(p.name) {
                                    repo = p.fullName
                                    cwd = ""
                                    kind = "durable"
                                    if !p.defaultHost.isEmpty { host = p.defaultHost }
                                    if !p.defaultAgent.isEmpty { agent = p.defaultAgent }
                                }
                            }
                        } label: {
                            option(repoLabel, icon: "folder")
                        }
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
            if agent == nil { agent = model.agents.first { $0.default }?.id }
            if !repo.isEmpty, let p = model.projects.first(where: { $0.fullName.lowercased() == repo.lowercased() }) {
                if !p.defaultHost.isEmpty { host = p.defaultHost }
                if !p.defaultAgent.isEmpty { agent = p.defaultAgent }
            }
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
            if let err { error = err } else { dismiss() }
        }
    }
}
