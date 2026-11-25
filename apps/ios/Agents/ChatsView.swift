import SwiftUI

/// Agent tasks as conversations, the way a chat app lists them: newest first, grouped by day.
struct ChatsList: View {
    @Environment(AppModel.self) private var model
    @State private var query: String = {
        #if DEBUG
        return UserDefaults.standard.string(forKey: "chatsQuery") ?? ""
        #else
        return ""
        #endif
    }()
    @State private var composing: Bool = {
        #if DEBUG
        // Simulator testing: `-sheet newChat` opens the new chat sheet.
        return UserDefaults.standard.string(forKey: "sheet") == "newChat"
        #else
        return false
        #endif
    }()

    private static func group(_ d: Date?) -> String {
        guard let d else { return "Older" }
        let cal = Calendar.current
        let days = cal.dateComponents([.day], from: cal.startOfDay(for: d), to: cal.startOfDay(for: Date())).day ?? 0
        return days <= 0 ? "Today" : days == 1 ? "Yesterday" : days < 7 ? "Previous 7 days" : days < 30 ? "Previous 30 days" : "Older"
    }

    private var groups: [(String, [AgentTask])] {
        let q = query.trimmingCharacters(in: .whitespaces).lowercased()
        let list = model.durable
            .filter { q.isEmpty || "\($0.title ?? "") \($0.goal) \($0.result ?? "")".lowercased().contains(q) }
            .sorted { ($0.startedAt ?? $0.createdAt) > ($1.startedAt ?? $1.createdAt) }
        var out: [(String, [AgentTask])] = []
        for t in list {
            let g = Self.group((t.startedAt ?? t.createdAt).date)
            if out.last?.0 == g { out[out.count - 1].1.append(t) } else { out.append((g, [t])) }
        }
        return out
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                HStack(spacing: 8) {
                    Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                    TextField("", text: $query, prompt: Text("Search chats").foregroundStyle(Color.text4))
                        .font(.inter(16)).foregroundStyle(Color.text1)
                        .submitLabel(.search)
                    if !query.isEmpty {
                        Button { query = "" } label: {
                            Image(systemName: "xmark.circle.fill").foregroundStyle(Color.text4)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Clear")
                    }
                }
                .padding(.horizontal, 14)
                .frame(height: 40)
                .background(Color.bg2, in: Capsule())
                .overlay(Capsule().strokeBorder(Color.line2))
                RoundButton(icon: "square.and.pencil", label: "New chat", size: 40) { composing = true }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 6)
            List {
                let gs = groups
                ForEach(gs, id: \.0) { g, tasks in
                    Text(g).font(.inter(13, .medium)).foregroundStyle(Color.text4)
                        .plainRow(top: 12, bottom: 4, horizontal: 20)
                    ForEach(tasks) { t in
                        Button { model.boardPath.append(t.id) } label: { row(t) }
                            .buttonStyle(.plain)
                            .plainRow(top: 0, bottom: 0, horizontal: 20)
                    }
                }
                if gs.isEmpty {
                    Text(query.isEmpty ? "No chats yet" : "No chats match").font(.inter(15)).foregroundStyle(Color.text3)
                        .plainRow(top: 24, horizontal: 20)
                }
            }
            .plainList()
            .scrollDismissesKeyboard(.immediately)
            .refreshable { await model.refresh() }
        }
        .sheet(isPresented: $composing) {
            NewChat { id in
                composing = false
                model.boardPath.append(id)
            }
        }
    }

    private func row(_ t: AgentTask) -> some View {
        HStack(spacing: 10) {
            Text(t.heading).font(.inter(16)).foregroundStyle(Color.text1).lineLimit(1)
            Spacer(minLength: 8)
            if !t.status.finished { StatusIcon(status: t.status, size: 13) }
            Text((t.finishedAt ?? t.startedAt ?? t.createdAt).ago).font(.inter(14)).monospacedDigit().foregroundStyle(Color.text4)
        }
        .frame(height: 46)
        .contentShape(Rectangle())
    }
}

/// A new chat: its first message becomes an agent task, which opens.
struct NewChat: View {
    let created: (Int) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var text = ""
    @State private var error: String?
    @State private var busy = false

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "New chat", close: { dismiss() }) { EmptyView() }
            Spacer(minLength: 0)
            Text("What should an agent work on?").font(.inter(20, .semibold)).tracking(-0.3).foregroundStyle(Color.text1)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
                .padding(.bottom, 16)
            if let error {
                Text(error).font(.inter(13)).foregroundStyle(Color.tRed).padding(.horizontal, 20).padding(.bottom, 8)
            }
            Composer(placeholder: "Describe the outcome and what done looks like", text: $text) { goal in
                guard !busy else { return }
                busy = true
                error = nil
                Task {
                    // Every way out clears it, the early return included.
                    defer { busy = false }
                    do {
                        guard let api = model.api else { return }
                        let t = try await api.create(goal: goal, kind: "durable", host: "ec2", cwd: nil, agent: nil)
                        await model.refresh()
                        created(t.id)
                    } catch {
                        if let msg = model.handleError(error) {
                            self.error = msg
                            text = goal
                        }
                    }
                }
            }
            .opacity(busy ? 0.5 : 1)
            Spacer(minLength: 0)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.medium, .large])
    }
}

/// Opens Claude Code's login on the server and hands over the ssh command that reaches it,
/// where Hanz signs in himself.
struct ClaudeLogin: View {
    var host = "ec2"
    var onDone: (() -> Void)?
    @Environment(AppModel.self) private var model
    @State private var attach: String?
    @State private var busy = false
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let attach {
                VStack(alignment: .leading, spacing: 6) {
                    step(1, "Paste this in a terminal on the Mac.")
                    step(2, "Sign in.")
                    step(3, "Come back\(onDone == nil ? "." : " and carry on.")")
                }
                CopyCommand(command: attach)
                if let onDone {
                    LinearButton(title: "Signed in, carry on", action: onDone)
                }
            } else {
                LinearButton(title: busy ? "Opening…" : "Open login", icon: "person.badge.key", primary: true, busy: busy, action: open)
            }
            if let error {
                Text(error).font(.inter(13)).foregroundStyle(Color.tRed)
            }
        }
        .animation(.easeOut(duration: 0.2), value: attach)
        #if DEBUG
        .task {
            // Simulator testing: `-demoLogin YES` presses Open login.
            if UserDefaults.standard.bool(forKey: "demoLogin"), attach == nil { open() }
        }
        #endif
    }

    private func step(_ n: Int, _ text: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text("\(n).").font(.inter(14)).monospacedDigit().foregroundStyle(Color.text4)
            Text(text).font(.inter(14)).foregroundStyle(Color.text2).fixedSize(horizontal: false, vertical: true)
        }
    }

    private func open() {
        busy = true
        error = nil
        Task {
            do {
                let a = try await model.api?.openLogin(host)
                attach = a
                UIPasteboard.general.string = a
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
            busy = false
        }
    }
}
