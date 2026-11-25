import SwiftUI

enum TodoSort: String, CaseIterable, Codable {
    case manual, due, name

    var name: String {
        switch self {
        case .manual: "Manual"
        case .due: "Due date"
        case .name: "Name"
        }
    }
}

/// A top-level todo and the todos indented under it.
struct TodoNode {
    let todo: Todo
    var children: [Todo]
}

/// Each list's nodes, in file order.
func todoTree(_ items: [Todo]) -> [String: [TodoNode]] {
    var out: [String: [TodoNode]] = [:]
    for t in items {
        var nodes = out[t.section] ?? []
        if (t.indent ?? 0) > 0, !nodes.isEmpty { nodes[nodes.count - 1].children.append(t) } else { nodes.append(TodoNode(todo: t, children: [])) }
        out[t.section] = nodes
    }
    return out
}

func sortedNodes(_ nodes: [TodoNode], _ sort: TodoSort) -> [TodoNode] {
    switch sort {
    case .manual: nodes
    case .name: nodes.sorted { $0.todo.text.localizedCompare($1.todo.text) == .orderedAscending }
    case .due: nodes.sorted { ($0.todo.due ?? "9999", $0.todo.line) < ($1.todo.due ?? "9999", $1.todo.line) }
    }
}

/// One row of the Tasks list.
enum TaskLine: Identifiable {
    case head(String), node(Todo), child(Todo), add(String), newList

    var id: String {
        switch self {
        case .head(let h): "h:\(h)"
        case .node(let t), .child(let t): t.key
        case .add(let h): "a:\(h)"
        case .newList: "new"
        }
    }
}

/// to do.md as lists you make, rename, reorder and collapse, with to-dos you drag between
/// them, tick, edit, date, sort and hand to an agent.
struct TasksView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var filter = "Open"
    @State private var adding: String?
    @State private var draft = ""
    @State private var renaming: String?
    @State private var newName = ""
    @State private var deleting: String?
    @State private var collapsed: Set<String>
    @State private var sorts: [String: TodoSort]

    init() {
        let collapsedRaw = UserDefaults.standard.string(forKey: "todoCollapsed") ?? "[]"
        let sortsRaw = UserDefaults.standard.string(forKey: "todoSorts") ?? "{}"
        let dec = JSONDecoder()
        let c = (try? dec.decode([String].self, from: Data(collapsedRaw.utf8))) ?? []
        let s = (try? dec.decode([String: TodoSort].self, from: Data(sortsRaw.utf8))) ?? [:]
        _collapsed = State(initialValue: Set(c))
        _sorts = State(initialValue: s)
    }

    private func sort(_ h: String) -> TodoSort { sorts[h] ?? .manual }

    private func setSort(_ h: String, _ s: TodoSort) {
        sorts[h] = s
        if let d = try? JSONEncoder().encode(sorts) {
            UserDefaults.standard.set(String(decoding: d, as: UTF8.self), forKey: "todoSorts")
        }
    }

    private func toggle(_ h: String) {
        if collapsed.contains(h) { collapsed.remove(h) } else { collapsed.insert(h) }
        if let d = try? JSONEncoder().encode(Array(collapsed).sorted()) {
            UserDefaults.standard.set(String(decoding: d, as: UTF8.self), forKey: "todoCollapsed")
        }
    }

    private var headings: [String] { model.todos?.headings ?? [] }

    private var tree: [String: [TodoNode]] {
        todoTree(model.todos?.items ?? []).mapValues { nodes in nodes.filter { filter == "All" || !$0.todo.done } }
    }

    private var lists: [String] {
        let t = tree
        return headings + t.keys.filter { !headings.contains($0) && !(t[$0] ?? []).isEmpty }.sorted()
    }

    private var lines: [TaskLine] {
        let t = tree
        var out: [TaskLine] = []
        for h in lists {
            out.append(.head(h))
            if collapsed.contains(h) { continue }
            for n in sortedNodes(t[h] ?? [], sort(h)) {
                out.append(.node(n.todo))
                out += n.children.map { .child($0) }
            }
            if adding == h { out.append(.add(h)) }
        }
        out.append(.newList)
        return out
    }

    var body: some View {
        @Bindable var model = model
        let items = model.todos?.items ?? []
        let lines = lines
        NavigationStack(path: $model.tasksPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "To-dos") {
                    RoundButton(icon: "plus", label: "New to-do") { add(to: lists.first ?? "") }
                }
                FilterPills(items: ["Open", "All"], selection: $filter, counts: model.todos == nil ? [:] : ["Open": items.filter { !$0.done }.count])
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
                List {
                    if let e = model.todosError {
                        ErrorRow(e)
                    }
                    ForEach(lines) { line in
                        row(line)
                    }
                    .onMove { from, to in drop(lines, from, to) }
                }
                .plainList()
                .animation(.smooth(duration: 0.3), value: lines.map(\.id) + [filter] + items.map { "\($0.done)" })
                .refreshable { await model.loadTodos() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            .task(id: model.todosEpoch) { await model.loadTodos() }
            .task(id: "\(phase == .active)-\(model.tab == "todos")") {
                guard phase == .active, model.tab == "todos" else { return }
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(model.connected ? 60 : 20))
                    if Task.isCancelled { break }
                    await model.loadTodos()
                }
            }
            #if DEBUG
            .task { await demo() }
            #endif
            .alert("Rename list", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
                TextField("Name", text: $newName)
                Button("Cancel", role: .cancel) {}
                Button("Rename") {
                    let to = newName.trimmingCharacters(in: .whitespaces)
                    if let h = renaming, !to.isEmpty, to != h { model.listOp("rename", h, to: to) }
                }
            }
            .confirmationDialog(deleteTitle, isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), titleVisibility: .visible) {
                Button("Delete list", role: .destructive) {
                    if let h = deleting { model.listOp("delete", h) }
                }
            }
        }
    }

    private var deleteTitle: String {
        guard let h = deleting else { return "" }
        let n = (model.todos?.items ?? []).filter { $0.section == h }.count
        return "Delete “\(h)” and its \(n) to-do\(n == 1 ? "" : "s")?"
    }

    private func add(to h: String) {
        if collapsed.contains(h) { toggle(h) }
        draft = ""
        adding = h
    }

    @ViewBuilder private func row(_ line: TaskLine) -> some View {
        switch line {
        case .head(let h):
            head(h).plainRow(top: 10, bottom: 2, horizontal: 20).moveDisabled(true)
        case .node(let t):
            TodoRow(todo: t, headings: headings) { model.tasksPath.append($0) }
        case .child(let t):
            TodoRow(todo: t, headings: headings, nested: true) { model.tasksPath.append($0) }.moveDisabled(true)
        case .add(let h):
            AddTodoRow(text: draft) { text in
                model.addTodo(text, under: h)
                adding = nil
            }
            .moveDisabled(true)
        case .newList:
            NewListRow { model.listOp("add", $0) }.moveDisabled(true)
        }
    }

    private func head(_ h: String) -> some View {
        let shut = collapsed.contains(h)
        let real = headings.contains(h)
        let title = h.isEmpty ? "To do" : h
        let count = (tree[h] ?? []).filter { !$0.todo.done }.count
        let i = headings.firstIndex(of: h) ?? 0
        let s = sort(h)
        return HStack(spacing: 0) {
            Button { withAnimation(.smooth(duration: 0.25)) { toggle(h) } } label: {
                HStack(spacing: 12) {
                    Image(systemName: shut ? "chevron.right" : "chevron.down")
                        .font(.system(size: 11, weight: .semibold)).foregroundStyle(Color.text3)
                        .frame(width: 24)
                    HStack(spacing: 8) {
                        Text(title).font(.inter(14, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                        Text("\(count)").font(.inter(14)).foregroundStyle(Color.text4).monospacedDigit()
                    }
                    Spacer(minLength: 0)
                }
                .frame(height: 32)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("\(title), \(count) open, \(shut ? "collapsed" : "expanded")")
            Menu {
                Picker("Sort", selection: Binding(get: { s }, set: { setSort(h, $0) })) {
                    ForEach(TodoSort.allCases, id: \.self) { Text($0.name).tag($0) }
                }
            } label: {
                Image(systemName: "arrow.up.arrow.down").font(.system(size: 13, weight: .medium))
                    .foregroundStyle(s == .manual ? Color.text3 : Color.text1)
                    .frame(width: 32, height: 32)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("Sort: \(s.name)")
            HeadAction(icon: "plus", label: "Add to \(title)") { add(to: h) }
            if real {
                Menu {
                    Button("Rename", systemImage: "pencil") {
                        newName = h
                        renaming = h
                    }
                    if i > 0 {
                        Button("Move up", systemImage: "arrow.up") { model.listOp("move", h, before: headings[i - 1]) }
                    }
                    if i < headings.count - 1 {
                        Button("Move down", systemImage: "arrow.down") {
                            model.listOp("move", h, before: i + 2 < headings.count ? headings[i + 2] : "")
                        }
                    }
                    Button("Delete list", systemImage: "trash", role: .destructive) {
                        if (model.todos?.items ?? []).contains(where: { $0.section == h }) { deleting = h } else { model.listOp("delete", h) }
                    }
                } label: {
                    Image(systemName: "ellipsis").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3)
                        .frame(width: 32, height: 32)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel("List actions")
            }
        }
    }

    /// A todo dropped at `to` in `lines`: into the list above it, before the to-do it lands above.
    private func drop(_ lines: [TaskLine], _ from: IndexSet, _ to: Int) {
        guard let f = from.first, case .node(let t) = lines[f] else { return }
        var list = lists.first ?? ""
        for i in stride(from: min(to, lines.count) - 1, through: 0, by: -1) {
            if case .head(let h) = lines[i] { list = h; break }
        }
        var before: Todo?
        var j = to
        scan: while j < lines.count {
            switch lines[j] {
            case .node(let x) where x.key != t.key:
                before = x
                break scan
            case .node, .child:
                j += 1
            default:
                break scan
            }
        }
        if sort(list) != .manual {
            if list == t.section { return }
            before = nil
        }
        model.moveTodo(t, to: list, before: before)
    }

    #if DEBUG
    nonisolated(unsafe) private static var demoRan = false

    /// Simulator testing: launch arguments that act as a person would, so a screenshot can check the result.
    private func demo() async {
        guard Demo.on, !Self.demoRan else { return }
        Self.demoRan = true
        let d = UserDefaults.standard
        try? await Task.sleep(for: .seconds(1.2))
        let items = model.todos?.items ?? []
        let find = { (text: String) in items.first { $0.text == text } }
        if let m = d.string(forKey: "demoMove"), let c = m.lastIndex(of: ":") {
            let text = String(m[..<c]), dest = String(m[m.index(after: c)...])
            let ls = lines
            if let f = ls.firstIndex(where: { if case .node(let x) = $0 { x.text == text } else { false } }) {
                var to: Int?
                if let h = ls.firstIndex(where: { $0.id == "h:\(dest)" }) {
                    var k = h + 1
                    while k < ls.count { if case .head = ls[k] { break }; if case .newList = ls[k] { break }; k += 1 }
                    to = k
                } else {
                    to = ls.firstIndex { if case .node(let x) = $0 { x.text == dest } else { false } }
                }
                if let to { drop(ls, IndexSet(integer: f), to) }
            }
        }
        if let a = d.string(forKey: "demoSort"), let c = a.lastIndex(of: ":"), let s = TodoSort(rawValue: String(a[a.index(after: c)...])) {
            setSort(String(a[..<c]), s)
        }
        if let h = d.string(forKey: "demoCollapse") { toggle(h) }
        if let n = d.string(forKey: "demoAddList") { model.listOp("add", n) }
        if let a = d.string(forKey: "demoAdd") { model.addTodo(a, under: headings.first ?? "") }
        if let a = d.string(forKey: "demoTyping") {
            draft = a
            adding = headings.first ?? ""
        }
        if let a = d.string(forKey: "demoTick"), let t = find(a) { model.editTodo(t, ["tick": true]) { $0.done.toggle() } }
        if let a = d.string(forKey: "demoDelete"), let t = find(a) { model.editTodo(t, ["delete": true]) }
        if let op = d.string(forKey: "demoListOp") {
            let p = op.split(separator: ":", maxSplits: 2).map(String.init)
            if p.count >= 2 {
                switch p[0] {
                case "rename": model.listOp("rename", p[1], to: p.count > 2 ? p[2] : nil)
                case "move": model.listOp("move", p[1], before: p.count > 2 ? p[2] : "")
                default: model.listOp(p[0], p[1])
                }
            }
        }
        if let h = d.string(forKey: "demoConfirmDelete") { deleting = h }
        if let h = d.string(forKey: "demoRename") {
            newName = h
            renaming = h
        }
        if d.bool(forKey: "demoUndo") {
            try? await Task.sleep(for: .seconds(1.5))
            model.toast?.undo?()
            model.toast = nil
        }
    }
    #endif
}

/// One todo: a round check, text you tap to edit, its due date and agent, and a menu.
struct TodoRow: View {
    let todo: Todo
    let headings: [String]
    var nested = false
    let openTask: (Int) -> Void
    @Environment(AppModel.self) private var model
    @State private var editing = false
    @State private var draft = ""
    @State private var dating = false
    @State private var moving = false
    @FocusState private var focused: Bool

    init(todo: Todo, headings: [String], nested: Bool = false, openTask: @escaping (Int) -> Void) {
        self.todo = todo
        self.headings = headings
        self.nested = nested
        self.openTask = openTask
        #if DEBUG
        // Simulator testing: `-sheet due` or `-sheet move` opens that sheet on the second todo.
        if Demo.on, todo.line == 7 {
            let sheet = UserDefaults.standard.string(forKey: "sheet")
            if sheet == "due" { _dating = State(initialValue: true) }
            if sheet == "move" { _moving = State(initialValue: true) }
        }
        #endif
    }

    private func tick() {
        model.editTodo(todo, todo.done ? ["untick": true] : ["tick": true]) { $0.done.toggle() }
    }

    private func setDue(_ v: String) {
        guard v != (todo.due ?? "") else { return }
        model.editTodo(todo, ["fields": ["due": v]]) { t in
            var f = t.fields ?? [:]
            f["due"] = v
            t.fields = f
        }
    }

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Button(action: tick) {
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
                        .onTapGesture { edit() }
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
                Menu {
                    Button("Today") { setDue(todayISO()) }
                    Button("Tomorrow") { setDue(isoString(Calendar.current.date(byAdding: .day, value: 1, to: Date()) ?? Date())) }
                    Button { setDue(isoString(nextWeek())) } label: {
                        Text("Next week")
                        Text(shortDate(isoString(nextWeek())))
                    }
                    Button("Pick a date…") { dating = true }
                    if todo.due != nil {
                        Button("Clear", systemImage: "xmark") { setDue("") }
                    }
                } label: {
                    Label("Due date", systemImage: "calendar")
                }
                Button("Move to…", systemImage: "arrow.right") { moving = true }
                Button("Edit", systemImage: "pencil") { edit() }
                Button(todo.done ? "Mark not done" : "Mark done", systemImage: "checkmark") { tick() }
                Button("Delete", systemImage: "trash", role: .destructive) { model.editTodo(todo, ["delete": true]) }
            } label: {
                Image(systemName: "ellipsis").font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3)
                    .frame(width: 32, height: 24)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("More")
        }
        .padding(.leading, nested ? 36 : 0)
        .plainRow(top: 10, bottom: 10, horizontal: 20)
        .swipeActions(edge: .leading) {
            Button(todo.done ? "Undo" : "Done", systemImage: todo.done ? "arrow.uturn.backward" : "checkmark", action: tick)
                .tint(.tIndigo)
        }
        .swipeActions(edge: .trailing) {
            if !todo.done && todo.task == nil {
                Button("Run", systemImage: "play") { model.runTodo(todo) }.tint(.swipeNeutral)
            }
        }
        .sheet(isPresented: $dating) { DueSheet(todo: todo) }
        .sheet(isPresented: $moving) { MoveSheet(todo: todo, lists: headings) }
    }

    private func edit() {
        draft = todo.text
        editing = true
    }

    private func commit() {
        editing = false
        let v = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        if !v.isEmpty && v != todo.text { model.editTodo(todo, ["text": v]) { $0.text = v } }
    }
}

/// A new to-do; a date typed at the end ("essay fri") shows as a pill and saves as its due date.
struct AddTodoRow: View {
    let done: (String) -> Void
    @State private var text: String
    @State private var finished = false
    @FocusState private var focused: Bool

    init(text: String = "", done: @escaping (String) -> Void) {
        self.done = done
        _text = State(initialValue: text)
    }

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
            if let due = parseDue(text).due {
                Pill(shortDate(due), icon: "calendar")
                    .transition(.opacity)
            }
        }
        .animation(.smooth(duration: 0.2), value: parseDue(text).due)
        .plainRow(top: 10, bottom: 10, horizontal: 20)
    }

    private func finish() {
        guard !finished else { return }
        finished = true
        done(text)
    }
}

/// The last row: makes a list.
struct NewListRow: View {
    let add: (String) -> Void
    @State private var naming = false
    @State private var name = ""
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "plus").font(.system(size: 13, weight: .medium)).foregroundStyle(Color.text3)
                .frame(width: 24)
            if naming {
                TextField("List name", text: $name)
                    .font(.inter(14, .medium))
                    .foregroundStyle(Color.text1)
                    .focused($focused)
                    .submitLabel(.done)
                    .onSubmit { focused = false }
                    .onChange(of: focused) { if !focused { finish() } }
                    .onAppear { focused = true }
            } else {
                Text("New list").font(.inter(14, .medium)).foregroundStyle(Color.text3)
                Spacer(minLength: 0)
            }
        }
        .frame(height: 32)
        .contentShape(Rectangle())
        .onTapGesture { if !naming { naming = true } }
        .accessibilityAddTraits(.isButton)
        .plainRow(top: 14, bottom: 2, horizontal: 20)
    }

    private func finish() {
        let n = name.trimmingCharacters(in: .whitespaces)
        naming = false
        name = ""
        if !n.isEmpty { add(n) }
    }
}

/// "Move to…": every other list, filtered as you type, and a new list by the typed name.
struct MoveSheet: View {
    let todo: Todo
    let lists: [String]
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var query: String = {
        #if DEBUG
        return UserDefaults.standard.string(forKey: "moveQuery") ?? ""
        #else
        return ""
        #endif
    }()

    private var q: String { query.trimmingCharacters(in: .whitespaces) }
    private var shown: [String] { lists.filter { $0 != todo.section && (q.isEmpty || $0.localizedCaseInsensitiveContains(q)) } }
    private var fresh: Bool { !q.isEmpty && !lists.contains { $0.caseInsensitiveCompare(q) == .orderedSame } }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Move to", close: { dismiss() }) { EmptyView() }
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                TextField("Search lists", text: $query)
                    .font(.inter(15))
                    .foregroundStyle(Color.text1)
                    .submitLabel(.done)
                    .onSubmit {
                        if let l = shown.first { move(l) } else if fresh { move(q) }
                    }
            }
            .padding(.horizontal, 12)
            .frame(height: 40)
            .background(Color.bg2, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
            .padding(.horizontal, 20)
            ScrollView {
                VStack(spacing: 0) {
                    ForEach(shown, id: \.self) { l in option("arrow.right", l) { move(l) } }
                    if fresh { option("plus", "New list “\(q)”") { move(q) } }
                }
                .padding(.horizontal, 20)
                .padding(.top, 8)
            }
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.medium, .large])
    }

    private func option(_ icon: String, _ title: String, _ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 12) {
                Image(systemName: icon).font(.system(size: 13, weight: .medium)).foregroundStyle(Color.text3).frame(width: 18)
                Text(title).font(.inter(15)).foregroundStyle(Color.text1).lineLimit(1)
                Spacer(minLength: 0)
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func move(_ list: String) {
        model.moveUnder(todo, list)
        dismiss()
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
