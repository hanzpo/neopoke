import SwiftUI

/// to do.md as a list: one section per heading, rows you tick, edit, date, move, or hand to an agent.
struct TasksView: View {
    @Environment(AppModel.self) private var model
    @State private var filter = "Open"
    @State private var adding: String?

    var body: some View {
        @Bindable var model = model
        let items = model.todos?.items ?? []
        let headings = model.todos?.headings ?? []
        let extra = items.map(\.section).reduce(into: [String]()) { if !headings.contains($1) && !$0.contains($1) { $0.append($1) } }
        NavigationStack(path: $model.tasksPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Tasks") {
                    RoundButton(icon: "plus", label: "New to-do") { adding = headings.first ?? "" }
                }
                FilterPills(items: ["Open", "All"], selection: $filter, counts: model.todos == nil ? [:] : ["Open": items.filter { !$0.done }.count])
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
                List {
                    if let e = model.todoError {
                        Text(e).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(bottom: 8, horizontal: 20)
                    }
                    ForEach(headings + extra, id: \.self) { h in
                        let rows = items.filter { $0.section == h && (filter == "All" || !$0.done) }
                        if !rows.isEmpty || adding == h || headings.contains(h) {
                            SectionHead(title: h.isEmpty ? "To do" : h, count: rows.filter { !$0.done }.count) {
                                HeadAction(icon: "plus", label: "Add to \(h.isEmpty ? "To do" : h)") { adding = h }
                            }
                            .plainRow(top: 10, bottom: 2, horizontal: 20)
                            ForEach(rows, id: \.key) { t in
                                TodoRow(todo: t, headings: headings) { model.tasksPath.append($0) }
                            }
                            if adding == h {
                                AddTodoRow { text in
                                    model.addTodo(text, under: h)
                                    adding = nil
                                }
                            }
                        }
                    }
                }
                .plainList()
                .animation(.smooth(duration: 0.3), value: items.map { "\($0.key)\($0.done)\(filter)" })
                .refreshable { await model.loadTodos() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            .task(id: model.todosEpoch) { await model.loadTodos() }
            .task {
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(model.connected ? 60 : 20))
                    await model.loadTodos()
                }
            }
        }
    }
}

/// One todo: a round check, text you tap to edit, its due date and agent, and a menu.
struct TodoRow: View {
    let todo: Todo
    let headings: [String]
    let openTask: (Int) -> Void
    @Environment(AppModel.self) private var model
    @State private var editing = false
    @State private var draft = ""
    @State private var dating = false
    @FocusState private var focused: Bool

    init(todo: Todo, headings: [String], openTask: @escaping (Int) -> Void) {
        self.todo = todo
        self.headings = headings
        self.openTask = openTask
        #if DEBUG
        // Simulator testing: `-sheet due` opens the date picker on the first dated todo.
        if UserDefaults.standard.string(forKey: "sheet") == "due", Demo.on, todo.line == 7 { _dating = State(initialValue: true) }
        #endif
    }

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Button {
                model.editTodo(todo, todo.done ? ["untick": true] : ["tick": true]) { $0.done.toggle() }
            } label: {
                Group {
                    if todo.done {
                        StatusIcon(status: .done, size: 18)
                    } else {
                        Circle().strokeBorder(Color.text4, lineWidth: 1.5).frame(width: 18, height: 18)
                    }
                }
                .frame(width: 24, height: 24)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(todo.done ? "Mark not done" : "Mark done")
            .sensoryFeedback(.success, trigger: todo.done) { _, new in new }
            VStack(alignment: .leading, spacing: 8) {
                if editing {
                    TextField("", text: $draft, axis: .vertical)
                        .font(.inter(16))
                        .foregroundStyle(Color.text1)
                        .focused($focused)
                        .submitLabel(.done)
                        .onChange(of: draft) {
                            if draft.contains("\n") {
                                draft = draft.replacingOccurrences(of: "\n", with: "")
                                focused = false
                            }
                        }
                        .onChange(of: focused) { if !focused { commit() } }
                        .onAppear { focused = true }
                } else {
                    Text(todo.text).font(.inter(16))
                        .foregroundStyle(todo.done ? Color.text4 : Color.text1)
                        .strikethrough(todo.done, color: .text4)
                        .lineSpacing(2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                        .onTapGesture {
                            draft = todo.text
                            editing = true
                        }
                }
                if todo.task != nil || todo.due != nil {
                    HStack(spacing: 6) {
                        if let task = todo.task {
                            if task.id > 0 {
                                Button { openTask(task.id) } label: {
                                    Pill(text: "#\(task.id) \(task.status.word)") { StatusIcon(status: task.status, size: 12) }
                                }
                                .buttonStyle(.plain)
                            } else {
                                Pill(text: "Starting") { StatusIcon(status: .queued, size: 12) }
                            }
                        }
                        if let due = todo.due {
                            Button { dating = true } label: {
                                Pill(text: shortDate(due), tint: !todo.done && due < todayISO() ? .tRed : .text3) { PillIcon(name: "calendar") }
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel("Due \(shortDate(due))")
                        }
                    }
                }
            }
            .padding(.top, 1)
            Menu {
                if !todo.done && todo.task == nil {
                    Button("Run with agent", systemImage: "play") { model.runTodo(todo) }
                }
                Button(todo.due == nil ? "Set due date" : "Change due date", systemImage: "calendar") { dating = true }
                ForEach(headings.filter { $0 != todo.section }, id: \.self) { h in
                    Button("Move to \(h)", systemImage: "arrow.right") { model.editTodo(todo, ["move_under": h]) }
                }
                Button("Delete", systemImage: "trash", role: .destructive) { model.editTodo(todo, ["delete": true]) }
            } label: {
                Image(systemName: "ellipsis").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3)
                    .frame(width: 32, height: 24)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("More")
        }
        .plainRow(top: 10, bottom: 10, horizontal: 20)
        .swipeActions(edge: .leading) {
            Button(todo.done ? "Undo" : "Done", systemImage: todo.done ? "arrow.uturn.backward" : "checkmark") {
                model.editTodo(todo, todo.done ? ["untick": true] : ["tick": true]) { $0.done.toggle() }
            }
            .tint(.tIndigo)
        }
        .swipeActions(edge: .trailing) {
            if !todo.done && todo.task == nil {
                Button("Run", systemImage: "play") { model.runTodo(todo) }.tint(.bg3)
            }
        }
        .sheet(isPresented: $dating) { DueSheet(todo: todo) }
    }

    private func commit() {
        editing = false
        let v = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        if !v.isEmpty && v != todo.text { model.editTodo(todo, ["text": v]) { $0.text = v } }
    }
}

struct AddTodoRow: View {
    let done: (String) -> Void
    @State private var text = ""
    @State private var finished = false
    @FocusState private var focused: Bool

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Circle().strokeBorder(Color.text4, lineWidth: 1.5).frame(width: 18, height: 18)
                .frame(width: 24, height: 24)
            TextField("New to-do", text: $text, axis: .vertical)
                .font(.inter(16))
                .foregroundStyle(Color.text1)
                .focused($focused)
                .submitLabel(.done)
                .padding(.top, 1)
                .onChange(of: text) {
                    if text.contains("\n") {
                        text = text.replacingOccurrences(of: "\n", with: "")
                        finish()
                    }
                }
                .onChange(of: focused) { if !focused { finish() } }
                .onAppear { focused = true }
        }
        .plainRow(top: 10, bottom: 10, horizontal: 20)
    }

    private func finish() {
        guard !finished else { return }
        finished = true
        done(text)
    }
}

/// Picks a todo's due date, or clears it.
struct DueSheet: View {
    let todo: Todo
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var date: Date

    init(todo: Todo) {
        self.todo = todo
        _date = State(initialValue: todo.due.flatMap(isoDay) ?? Date())
    }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Due date", close: { dismiss() }) {
                RoundButton(icon: "checkmark", label: "Save", size: 40) {
                    set(isoString(date))
                }
            }
            DatePicker("Due date", selection: $date, displayedComponents: .date)
                .datePickerStyle(.graphical)
                .labelsHidden()
                .tint(.accent)
                .padding(.horizontal, 16)
            if todo.due != nil {
                Button { set("") } label: {
                    HStack(spacing: 10) {
                        Image(systemName: "xmark.circle").font(.system(size: 14, weight: .medium))
                        Text("Remove due date").font(.inter(15, .medium))
                        Spacer(minLength: 0)
                    }
                    .foregroundStyle(Color.text2)
                    .frame(height: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .padding(.horizontal, 20)
            }
            Spacer(minLength: 0)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.height(todo.due == nil ? 420 : 464)])
    }

    private func set(_ v: String) {
        if v != (todo.due ?? "") {
            model.editTodo(todo, ["fields": ["due": v]]) { t in
                var f = t.fields ?? [:]
                f["due"] = v
                t.fields = f
            }
        }
        dismiss()
    }
}

private let dayFormat: DateFormatter = {
    let f = DateFormatter()
    f.calendar = Calendar(identifier: .gregorian)
    f.locale = Locale(identifier: "en_US_POSIX")
    f.dateFormat = "yyyy-MM-dd"
    return f
}()

func isoDay(_ s: String) -> Date? { dayFormat.date(from: String(s.prefix(10))) }
func isoString(_ d: Date) -> String { dayFormat.string(from: d) }
func todayISO() -> String { isoString(Date()) }

/// "Today", "Tomorrow", "Yesterday", else "Nov 12".
func shortDate(_ iso: String) -> String {
    guard let d = isoDay(iso) else { return iso }
    let cal = Calendar.current
    let days = cal.dateComponents([.day], from: cal.startOfDay(for: Date()), to: cal.startOfDay(for: d)).day ?? 0
    switch days {
    case 0: return "Today"
    case 1: return "Tomorrow"
    case -1: return "Yesterday"
    default: return d.formatted(.dateTime.month(.abbreviated).day())
    }
}
