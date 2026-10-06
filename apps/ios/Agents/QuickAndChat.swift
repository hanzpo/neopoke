import SwiftUI

struct QuickJobsView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        NavigationStack {
            List {
                if model.loaded && model.quick.isEmpty {
                    Text("No quick jobs yet. neo starts these for small lookups.").foregroundStyle(Color.fg3).listRowBackground(Color.clear)
                }
                ForEach(model.quick.prefix(80)) { t in
                    NavigationLink(value: t.id) {
                        VStack(alignment: .leading, spacing: 4) {
                            HStack {
                                Lozenge(status: t.status)
                                Spacer()
                                Text((t.startedAt ?? t.createdAt).ago).font(.caption).foregroundStyle(Color.fg3)
                            }
                            Text(t.goal).font(.subheadline.weight(.medium)).foregroundStyle(Color.fgStrong).lineLimit(2)
                            if let line = t.status == .running ? t.progress : (t.result ?? t.error) {
                                Text(line).font(.footnote).foregroundStyle(Color.fg2).lineLimit(2)
                            }
                        }
                        .padding(.vertical, 4)
                    }
                    .listRowBackground(Color.surface)
                    .swipeActions {
                        if t.status.finished {
                            Button("Hide") { Task { _ = await model.run { try await $0.hide(t.id, true) } } }.tint(.surface3)
                        }
                    }
                }
            }
            .scrollContentBackground(.hidden)
            .background(Color.bg)
            .navigationTitle("Quick jobs")
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            .refreshable { await model.refresh() }
            .toolbar {
                if model.quick.contains(where: { $0.status.finished }) {
                    Button("Hide finished") { Task { _ = await model.run { try await $0.hideFinished(kind: "ephemeral") } } }
                }
            }
        }
    }
}

/// Talking to neo. Same conversation as the Matrix room; messages are mirrored there.
struct ChatView: View {
    @Environment(AppModel.self) private var model
    @State private var chat: ChatState?
    @State private var pending: [String] = []
    @State private var draft = ""
    @FocusState private var focused: Bool

    var body: some View {
        NavigationStack {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 12) {
                        ForEach(chat?.turns ?? []) { t in bubble(t.role == "user", t.text, t.ts) }
                        ForEach(Array(pending.enumerated()), id: \.offset) { _, p in bubble(true, p, nil).opacity(0.6) }
                        if chat?.busy == true || !pending.isEmpty {
                            HStack(spacing: 6) {
                                StatusIcon(status: .running, size: 11)
                                Text("neo is replying").font(.footnote).foregroundStyle(Color.fg2)
                            }
                        }
                        Color.clear.frame(height: 1).id("end")
                    }
                    .padding(16)
                }
                .onChange(of: chat?.turns.count) { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
                .onChange(of: pending.count) { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
                .scrollDismissesKeyboard(.interactively)
            }
            .background(Color.bg)
            .safeAreaInset(edge: .bottom) { composer }
            .navigationTitle("Chat with neo")
            .navigationBarTitleDisplayMode(.inline)
            .task {
                while !Task.isCancelled {
                    if let api = model.api, let c = try? await api.chat() {
                        chat = c
                        let mine = c.turns.filter { $0.role == "user" }.map(\.text)
                        pending.removeAll { mine.contains($0) }
                    }
                    try? await Task.sleep(for: .seconds(2.5))
                }
            }
        }
    }

    private var composer: some View {
        HStack(alignment: .bottom, spacing: 8) {
            TextField("Message neo…", text: $draft, axis: .vertical)
                .lineLimit(1...6)
                .focused($focused)
                .padding(.horizontal, 12).padding(.vertical, 9)
                .background(Color.surface, in: RoundedRectangle(cornerRadius: 18))
                .overlay(RoundedRectangle(cornerRadius: 18).strokeBorder(focused ? Color.gOrange : Color.line))
            Button {
                let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !text.isEmpty else { return }
                draft = ""
                pending.append(text)
                Task { _ = await model.run { try await $0.say(text) } }
            } label: {
                Image(systemName: "arrow.up.circle.fill").font(.system(size: 32)).foregroundStyle(draft.isEmpty ? Color.fg3 : Color.gOrange)
            }
            .disabled(draft.trimmingCharacters(in: .whitespaces).isEmpty)
            .accessibilityLabel("Send")
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .background(.ultraThinMaterial)
    }

    private func bubble(_ mine: Bool, _ text: String, _ ts: String?) -> some View {
        VStack(alignment: mine ? .trailing : .leading, spacing: 3) {
            HStack(spacing: 6) {
                Text(mine ? "You" : "neo").font(.caption.weight(.semibold)).foregroundStyle(Color.fg2)
                if let d = ts?.date { Text(d.formatted(date: .omitted, time: .shortened)).font(.caption).foregroundStyle(Color.fg3) }
            }
            Text(mine ? AttributedString(text) : markdown(text))
                .font(.subheadline)
                .foregroundStyle(mine ? Color.fgStrong : Color.fg)
                .textSelection(.enabled)
                .padding(.horizontal, 12).padding(.vertical, 9)
                .background(mine ? Color.gOrange.opacity(0.16) : Color.surface, in: RoundedRectangle(cornerRadius: 14))
                .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(mine ? Color.gOrange.opacity(0.3) : Color.line))
        }
        .frame(maxWidth: .infinity, alignment: mine ? .trailing : .leading)
        .padding(mine ? .leading : .trailing, 40)
    }
}
