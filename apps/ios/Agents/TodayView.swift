import SwiftUI

/// Home: a greeting, then the day at a glance: agents waiting on Hanz, what's due, the
/// calendar, deadlines and mail.
struct TodayView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @Environment(\.openURL) private var openURL
    private static let angleRegex = try! NSRegularExpression(pattern: #"<.*>"#)
    @State private var archiveHelp: Bool = {
        #if DEBUG
        // Simulator testing: `-sheet archive` opens the Allow archiving sheet.
        return UserDefaults.standard.string(forKey: "sheet") == "archive"
        #else
        return false
        #endif
    }()

    var body: some View {
        @Bindable var model = model
        let data = model.today
        let headings = model.todos?.headings ?? []
        NavigationStack(path: $model.todayPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Home") { EmptyView() }
                ScrollViewReader { proxy in
                List {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(greeting(data?.name)).font(.inter(20, .semibold)).tracking(-0.3).foregroundStyle(Color.text1)
                        Text(Date().formatted(.dateTime.weekday(.wide).month(.wide).day())).font(.inter(15)).foregroundStyle(Color.text3)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .plainRow(top: 2, bottom: 10, horizontal: 20)
                    if let e = model.todayError {
                        ErrorRow(e)
                    }
                    if data == nil && model.todayError == nil {
                        HStack {
                            Spacer()
                            ProgressView()
                            Spacer()
                        }
                        .plainRow(top: 32, horizontal: 20)
                    }
                    if let data {
                        let waiting = waitingTasks(data)
                        let activeEvents = data.events.filter { (eventDate($0.end) ?? .distantFuture) > Date() }
                        if waiting.isEmpty && data.todos.isEmpty && activeEvents.isEmpty && data.eventsError == nil && data.deadlines.isEmpty && data.inbox.isEmpty {
                            Text("All clear for today.").font(.inter(15)).foregroundStyle(Color.text3)
                                .plainRow(top: 20, horizontal: 20)
                        }
                        if !waiting.isEmpty {
                            SectionHead(title: "Needs you", count: waiting.count) {
                                StatusIcon(status: .blocked, size: 14)
                            } trailing: { EmptyView() }
                                .plainRow(top: 8, bottom: 4, horizontal: 20)
                            ForEach(waiting) { t in
                                Button { model.todayPath.append(t.id) } label: { TaskRow(task: t) }
                                    .buttonStyle(.plain)
                                    .plainRow(top: 8, bottom: 8, horizontal: 20)
                            }
                        }
                        if !data.todos.isEmpty {
                            SectionHead(title: "To do", count: data.todos.filter { !$0.done }.count) {
                                Button("All tasks") { model.tab = "todos" }
                                    .buttonStyle(.plain)
                                    .font(.inter(13, .medium))
                                    .foregroundStyle(Color.text3)
                            }
                            .plainRow(top: 14, bottom: 2, horizontal: 20)
                            ForEach(data.todos, id: \.key) { t in
                                TodoRow(todo: t, headings: headings) { model.todayPath.append($0) }
                            }
                        }
                        calendar(data)
                        if !data.deadlines.isEmpty {
                            SectionHead(title: "Deadlines", count: data.deadlines.count)
                                .plainRow(top: 14, bottom: 2, horizontal: 20)
                            ForEach(data.deadlines, id: \.self) { d in
                                Button { open(d.url) } label: {
                                    LifeRow(icon: "graduationcap", title: d.title, sub: d.course, meta: dueWords(d.due),
                                            metaColor: (d.due.date ?? .distantFuture).timeIntervalSinceNow < 2 * 86400 ? .tOrange : .text4)
                                }
                                .buttonStyle(.plain)
                                .plainRow(top: 8, bottom: 8, horizontal: 20)
                            }
                        }
                        if !data.inbox.isEmpty {
                            let can = data.canArchive == true
                            SectionHead(title: "Inbox", count: data.inbox.count) {
                                if !can {
                                    Button("Allow archiving") { archiveHelp = true }
                                        .buttonStyle(.plain)
                                        .font(.inter(13, .medium))
                                        .foregroundStyle(Color.text3)
                                }
                            }
                                .plainRow(top: 14, bottom: 2, horizontal: 20)
                                .id("inbox")
                            ForEach(data.inbox, id: \.id) { m in
                                HStack(alignment: .top, spacing: 4) {
                                    Button { open("https://mail.google.com/mail/u/0/#all/\(m.id)") } label: {
                                        LifeRow(icon: "envelope", title: m.subject.isEmpty ? "(no subject)" : m.subject, sub: sender(m.from), meta: nil)
                                    }
                                    .buttonStyle(.plain)
                                    Button { model.archiveMail(m.id) } label: {
                                        Image(systemName: can ? "archivebox" : "xmark").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                                            .frame(width: 32, height: 42)
                                            .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel(can ? "Archive" : "Remove from Home")
                                    .padding(.trailing, -6)
                                }
                                .plainRow(top: 8, bottom: 8, horizontal: 20)
                                .swipeActions(edge: .trailing) {
                                    Button(can ? "Archive" : "Remove", systemImage: can ? "archivebox" : "xmark") { model.archiveMail(m.id) }.tint(.tIndigo)
                                }
                            }
                        }
                    }
                }
                .plainList()
                .animation(.smooth(duration: 0.3), value: (data?.todos.map { "\($0.key)\($0.done)" } ?? []) + (data?.inbox.map(\.id) ?? []))
                .refreshable { await model.loadToday() }
                #if DEBUG
                .task {
                    // Simulator testing: `-scrollTo inbox` scrolls to the mail.
                    guard let to = UserDefaults.standard.string(forKey: "scrollTo") else { return }
                    try? await Task.sleep(for: .seconds(0.8))
                    proxy.scrollTo(to, anchor: .top)
                }
                #endif
                }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: Int.self) { TaskDetailView(id: $0) }
            .sheet(isPresented: $archiveHelp) { ArchiveHelp().presentationDetents([.height(290)]) }
            .task(id: model.todosEpoch) { await model.loadToday() }
            #if DEBUG
            .task {
                // Simulator testing: `-demoArchive 18f2a` archives that mail once Today has loaded.
                guard Demo.on, let id = UserDefaults.standard.string(forKey: "demoArchive") else { return }
                try? await Task.sleep(for: .seconds(1.2))
                model.archiveMail(id)
            }
            #endif
            .task(id: "\(phase == .active)-\(model.tab == "home")") {
                guard phase == .active, model.tab == "home" else { return }
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(30))
                    if Task.isCancelled { break }
                    await model.loadToday()
                }
            }
        }
    }

    private func greeting(_ name: String?) -> String {
        let h = Calendar.current.component(.hour, from: Date())
        let g = h >= 5 && h < 12 ? "Good morning" : h >= 12 && h < 17 ? "Good afternoon" : h >= 17 && h < 22 ? "Good evening" : "Good night"
        guard let name, !name.isEmpty else { return g }
        return "\(g), \(name)"
    }

    /// The live copies of waiting tasks, so a task that moved on drops off at once.
    private func waitingTasks(_ data: Today) -> [AgentTask] {
        let live = Dictionary(model.tasks.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        return data.waiting.map { live[$0.id] ?? $0 }.filter { $0.status == .blocked || $0.status == .awaiting }
            .sorted { ($0.status == .blocked ? 0 : 1, -$0.id) < ($1.status == .blocked ? 0 : 1, -$1.id) }
    }

    @ViewBuilder private func calendar(_ data: Today) -> some View {
        let events = data.events.filter { (eventDate($0.end) ?? .distantFuture) > Date() }
        if data.eventsError != nil || !events.isEmpty {
            SectionHead(title: "Calendar")
                .plainRow(top: 14, bottom: 2, horizontal: 20)
            if let e = data.eventsError {
                Text(e).font(.inter(14)).foregroundStyle(Color.text3).plainRow(top: 4, bottom: 8, horizontal: 20)
            }
            let days = events.reduce(into: [(String, [Today.Event])]()) { out, e in
                let day = dayName(eventDate(e.start) ?? Date())
                if let i = out.firstIndex(where: { $0.0 == day }) { out[i].1.append(e) } else { out.append((day, [e])) }
            }
            ForEach(days, id: \.0) { day, list in
                Text(day).font(.inter(13, .medium)).foregroundStyle(Color.text4)
                    .plainRow(top: 8, bottom: 2, horizontal: 20)
                ForEach(list, id: \.self) { e in
                    Button { open(e.link) } label: {
                        HStack(alignment: .firstTextBaseline, spacing: 12) {
                            Text(e.allDay == true ? "All day" : (eventDate(e.start)?.formatted(date: .omitted, time: .shortened) ?? ""))
                                .font(.inter(15)).monospacedDigit().foregroundStyle(Color.text3)
                                .frame(width: 72, alignment: .leading)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(e.summary).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                                if let l = e.location, !l.isEmpty {
                                    Text(l).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(1)
                                }
                            }
                            Spacer(minLength: 0)
                        }
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .plainRow(top: 8, bottom: 8, horizontal: 20)
                }
            }
        }
    }

    private func open(_ link: String?) {
        if let link, !link.isEmpty, let u = URL(string: link) { openURL(u) }
    }

    private func sender(_ from: String) -> String {
        let range = NSRange(from.startIndex..., in: from)
        let stripped = Self.angleRegex.stringByReplacingMatches(in: from, range: range, withTemplate: "")
        let name = stripped.trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\""))
        return name.isEmpty ? from : name
    }

    private func dueWords(_ iso: String) -> String {
        guard let d = iso.date ?? isoDay(iso) else { return iso }
        let day = dayName(d)
        if day == "Today" || day == "Tomorrow" { return "\(day), \(d.formatted(date: .omitted, time: .shortened))" }
        return d.formatted(.dateTime.weekday(.abbreviated).month(.abbreviated).day())
    }
}

/// An event's start or end: a timestamp, or a bare date for all-day events.
func eventDate(_ s: String) -> Date? { s.date ?? isoDay(s) }

func dayName(_ d: Date) -> String {
    let cal = Calendar.current
    if cal.isDateInToday(d) { return "Today" }
    if cal.isDateInTomorrow(d) { return "Tomorrow" }
    return d.formatted(.dateTime.weekday(.wide))
}

/// A plain Linear row: a glyph, a title, a second line, and something on the right.
struct LifeRow: View {
    let icon: String
    let title: String
    let sub: String?
    let meta: String?
    var metaColor: Color = .text4

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: icon).font(.system(size: 15, weight: .medium)).foregroundStyle(Color.text3)
                .frame(width: 18, height: 22)
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                HStack(alignment: .lastTextBaseline, spacing: 12) {
                    if let sub, !sub.isEmpty {
                        Text(sub).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(1)
                    }
                    Spacer(minLength: 0)
                    if let meta {
                        Text(meta).font(.inter(15)).foregroundStyle(metaColor).monospacedDigit().lineLimit(1)
                    }
                }
            }
        }
        .contentShape(Rectangle())
    }
}

/// Archiving needs Gmail's modify permission, granted once from the laptop.
struct ArchiveHelp: View {
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            SheetHeader(title: "Allow archiving", close: { dismiss() }) { EmptyView() }
            VStack(alignment: .leading, spacing: 16) {
                Text("Archiving needs Gmail's modify permission. Run this on the laptop and approve it in the browser. Until then, the button only removes mail from Home.")
                    .font(.inter(15)).lineSpacing(3).foregroundStyle(Color.text2)
                CopyCommand(command: "cd ~/projects/neopoke/apps/agent && go run ./cmd/neopoke google-consent")
            }
            .padding(.horizontal, 20)
            Spacer(minLength: 0)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
    }
}
