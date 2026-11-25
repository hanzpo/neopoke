import SwiftUI

private let rooms = ["notify.room", "inbox.room", "school.room", "errors.room", "swejobs.room"]
private let agentNames = ["claude": "Claude", "codex": "Codex", "opencode": "OpenCode"]

private let settingSections: [(name: String, has: (String) -> Bool)] = [
    ("Appearance", { _ in false }),
    ("You", { $0.hasPrefix("profile.") }),
    ("Agents", { $0.hasPrefix("durable.") || $0.hasPrefix("workers.") }),
    ("Models", { $0.hasPrefix("model.") }),
    ("Chat and memory", { $0.hasPrefix("thread.") || $0.hasPrefix("memory.") }),
    ("Email and calendar", { $0.hasPrefix("email.") || $0.hasPrefix("calendar.") || $0.hasPrefix("brief.") }),
    ("School", { $0.hasPrefix("d2l.") || $0.hasPrefix("courses.") || $0.hasPrefix("deadlines.") }),
    ("Internships", { $0.hasPrefix("swejobs.") && !rooms.contains($0) }),
    ("Rooms", { rooms.contains($0) }),
    ("Logins", { $0.hasPrefix("sites.") }),
]

/// Every daemon setting, grouped, each saved as soon as it changes.
struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @State private var list: [Setting]?
    @State private var error: String?
    @State private var errors: [String: String] = [:]
    @State private var confirmSignOut = false

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.settingsPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Settings") { EmptyView() }
                List {
                    if let error { ErrorRow(error) }
                    ForEach(settingSections, id: \.name) { s in
                        Button { model.settingsPath.append(s.name) } label: {
                            HStack {
                                Text(s.name).font(.inter(16, .medium)).foregroundStyle(Color.text1)
                                Spacer(minLength: 0)
                                Image(systemName: "chevron.right").font(.system(size: 12, weight: .semibold)).foregroundStyle(Color.text4)
                            }
                            .frame(height: 48)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .plainRow(horizontal: 20)
                    }
                    Button { confirmSignOut = true } label: {
                        HStack(spacing: 10) {
                            Image(systemName: "rectangle.portrait.and.arrow.right").font(.system(size: 15, weight: .medium))
                            Text("Sign out").font(.inter(16, .medium))
                            Spacer(minLength: 0)
                        }
                        .foregroundStyle(Color.tRed)
                        .frame(height: 48)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .plainRow(top: 16, horizontal: 20)
                }
                .plainList()
                .refreshable { await load() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: String.self) { name in page(name) }
            .confirmationDialog("Sign out of Neopoke?", isPresented: $confirmSignOut, titleVisibility: .visible) {
                Button("Sign out", role: .destructive) { model.signOut() }
            }
        }
        .task { await load() }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            list = try await api.settings()
            error = nil
        } catch {
            if let msg = model.handleError(error) {
                self.error = msg
            }
        }
    }

    private var offered: [String] { list?.first { $0.key == "durable.agents" }?.value.strings ?? [] }

    private func page(_ name: String) -> some View {
        let has = settingSections.first { $0.name == name }?.has ?? { _ in false }
        let shown = (list ?? []).filter { s in
            guard has(s.key) else { return false }
            guard s.key.hasPrefix("durable.model.") else { return true }
            return offered.contains(String(s.key.dropFirst("durable.model.".count)))
        }
        return VStack(spacing: 0) {
            PageHeader(title: name) { EmptyView() }
            List {
                if let error { ErrorRow(error) }
                if name == "Appearance" {
                    row(label: "Theme", description: nil, inline: false) {
                        FilterPills(items: ["System", "Dark", "Light"], selection: Binding(get: { model.theme }, set: { model.theme = $0 }), compact: true)
                    }
                }
                if name == "Agents" {
                    row(label: "Claude login", description: "Sign Claude Code in again on the server when its login lapses", inline: false) {
                        ClaudeLogin()
                    }
                }
                if name != "Appearance" && list == nil && error == nil {
                    HStack {
                        Spacer()
                        ProgressView()
                        Spacer()
                    }
                    .plainRow(top: 32, horizontal: 20)
                } else if name != "Appearance" && name != "Agents" && list != nil && shown.isEmpty && error == nil {
                    Text("No settings in this section.").font(.inter(15)).foregroundStyle(Color.text3)
                        .plainRow(top: 20, horizontal: 20)
                }
                ForEach(shown) { s in
                    row(label: s.label ?? s.key, description: s.description, error: errors[s.key], inline: s.type == "boolean",
                        reset: s.overridden ? { reset(s) } : nil, resetTo: s.default?.shown) {
                        control(s)
                    }
                }
            }
            .plainList()
            .scrollDismissesKeyboard(.interactively)
            .refreshable { await load() }
        }
        .background { Color.bg.ignoresSafeArea() }
        .toolbar(.hidden, for: .navigationBar)
    }

    private func row<C: View>(label: String, description: String?, error: String? = nil, inline: Bool,
                              reset: (() -> Void)? = nil, resetTo: String? = nil, @ViewBuilder control: () -> C) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .top, spacing: 12) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(label).font(.inter(16, .medium)).foregroundStyle(Color.text1)
                        .accessibilityHint(description ?? "")
                    if let error { Text(error).font(.inter(13)).foregroundStyle(Color.tRed) }
                }
                Spacer(minLength: 0)
                if inline { control() }
            }
            if !inline { control() }
            if let reset {
                Button("Reset to \(resetTo ?? "default")", action: reset)
                    .buttonStyle(.plain).font(.inter(14, .medium)).foregroundStyle(Color.text3)
            }
        }
        .padding(.vertical, 14)
        .overlay(alignment: .bottom) { Rectangle().fill(Color.line).frame(height: 1) }
        .plainRow(horizontal: 20)
    }

    @ViewBuilder private func control(_ s: Setting) -> some View {
        if s.type == "boolean" {
            Toggle("", isOn: Binding(get: { s.value.bool == true }, set: { save(s, .bool($0)) }))
                .labelsHidden()
                .tint(.tIndigo)
        } else if s.type == "string[]", let choices = s.choices {
            let value = s.value.strings
            FlowLayout(spacing: 6) {
                ForEach(choices, id: \.self) { c in
                    let on = value.contains(c)
                    Button {
                        let next = on ? value.filter { $0 != c } : choices.filter { $0 == c || value.contains($0) }
                        save(s, .array(next.map { .string($0) }))
                    } label: {
                        HStack(spacing: 4) {
                            if on { Image(systemName: "checkmark").font(.system(size: 10, weight: .bold)) }
                            Text(agentNames[c] ?? c).font(.inter(14, .medium))
                        }
                        .foregroundStyle(on ? Color.text1 : Color.text3)
                        .padding(.horizontal, 11)
                        .frame(height: 32)
                        .background(on ? Color.active : Color.clear, in: Capsule())
                        .overlay(Capsule().strokeBorder(on ? Color.line3 : Color.line2))
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .disabled(on && value.count == 1)
                    .accessibilityAddTraits(on ? .isSelected : [])
                }
            }
        } else if s.type == "string", let choices = s.choices {
            let options = s.key == "durable.agent" ? choices.filter { offered.contains($0) } : choices
            let current = s.value.string ?? ""
            Menu {
                Picker(s.label ?? s.key, selection: Binding(get: { current }, set: { save(s, .string($0)) })) {
                    ForEach(options, id: \.self) { Text(agentNames[$0] ?? $0).tag($0) }
                }
            } label: {
                HStack(spacing: 6) {
                    Text(agentNames[current] ?? current).font(.inter(15, .medium)).foregroundStyle(Color.text1)
                    Image(systemName: "chevron.up.chevron.down").font(.system(size: 10, weight: .semibold)).foregroundStyle(Color.text4)
                }
                .padding(.horizontal, 14)
                .frame(height: 38)
                .background(Color.pop, in: Capsule())
                .overlay(Capsule().strokeBorder(Color.line2))
            }
        } else if s.type == "string[]" {
            let text = s.value.strings.joined(separator: "\n")
            CommitField(value: text, prompt: "One per line", multiline: true) { v in
                save(s, .array(v.split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }.map { .string($0) }))
            }
        } else if s.type == "number" {
            CommitField(value: s.value.shown, prompt: s.default?.shown ?? "", input: "number") { v in
                if let n = Double(v) { save(s, .number(n)) }
            }
        } else {
            CommitField(value: s.value.string ?? s.value.shown, prompt: "Default") { save(s, .string($0)) }
        }
    }

    private func save(_ s: Setting, _ value: JSONValue) {
        done(s.key, reset: false) { try await $0.setSetting(s.key, value) }
    }

    private func reset(_ s: Setting) {
        done(s.key, reset: true) { try await $0.resetSetting(s.key) }
    }

    private func done(_ key: String, reset: Bool, _ call: @escaping (API) async throws -> JSONValue) {
        Task {
            guard let api = model.api else { return }
            do {
                let v = try await call(api)
                errors[key] = nil
                if let i = list?.firstIndex(where: { $0.key == key }) {
                    list?[i].value = v
                    list?[i].overridden = !reset
                }
                if key.hasPrefix("durable.agent") {
                    model.agents = []
                    await model.loadAgents()
                }
            } catch {
                if let msg = model.handleError(error) {
                    errors[key] = msg
                }
            }
        }
    }
}
