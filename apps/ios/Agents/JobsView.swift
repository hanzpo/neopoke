import SwiftUI
import UniformTypeIdentifiers

let jobStages: [(String, String)] = [
    ("new", "New"), ("saved", "Saved"), ("filling", "Filling"), ("review", "Ready to review"), ("fill_failed", "Couldn't fill"),
    ("applied", "Applied"), ("assessment", "Assessment"), ("interviewing", "Interviewing"), ("offer", "Offer"), ("accepted", "Accepted"),
    ("declined", "Declined"), ("rejected", "Rejected"), ("withdrawn", "Withdrawn"), ("skipped", "Skipped"),
]

func stageName(_ s: String) -> String { jobStages.first { $0.0 == s }?.1 ?? s }

func stageColor(_ s: String) -> Color {
    switch s {
    case "new": .tBlue
    case "saved": .text2
    case "filling", "review": .tYellow
    case "fill_failed", "rejected": .tRed
    case "applied", "assessment", "interviewing": .tIndigo
    case "offer", "accepted": .tGreen
    default: .text4
    }
}

/// Groups of stages the filter offers, each a view of the pipeline.
private let jobFilters: [(label: String, stages: [String])] = [
    ("To apply", ["new", "saved", "filling", "review", "fill_failed"]),
    ("Ready to review", ["review"]),
    ("In progress", ["applied", "assessment", "interviewing", "offer"]),
    ("Closed", ["accepted", "declined", "rejected", "withdrawn"]),
    ("Skipped", ["skipped"]),
    ("All", []),
]

/// The jobs and their allowed moves, shared by the list and a job's page.
@MainActor @Observable
final class JobsStore {
    var jobs: [Job]?
    var moves: [String: [String]] = [:]
    var error: String?
    weak var model: AppModel?
    private var health = FetchHealth()
    /// Jobs with an in-flight local mutation; background polls preserve their local copy.
    private var inFlight: [Int: Int] = [:]

    func next(_ j: Job) -> [String] { moves[j.stage] ?? [] }

    func load() async {
        guard let api = model?.api else { return }
        do {
            let r = try await api.jobs()
            let existing = Dictionary((jobs ?? []).map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            jobs = r.jobs.map { fetched in
                if (inFlight[fetched.id] ?? 0) > 0, let local = existing[fetched.id] { return local }
                return fetched
            }
            moves = r.moves
            model?.jobsReview = (jobs ?? r.jobs).filter { $0.stage == "review" }.count
            error = nil
            health.ok()
        } catch APIError.signedOut {
            model?.signOut()
        } catch {
            if API.isCancellation(error) { return }
            self.error = health.failed(error) ?? self.error
        }
    }

    func patch(_ j: Job) {
        if let i = jobs?.firstIndex(where: { $0.id == j.id }) { jobs?[i] = j }
    }

    private func beginMutation(_ id: Int) {
        inFlight[id, default: 0] += 1
    }

    private func endMutation(_ id: Int) {
        let next = (inFlight[id] ?? 1) - 1
        if next <= 0 { inFlight.removeValue(forKey: id) } else { inFlight[id] = next }
    }

    func move(_ j: Job, _ stage: String) {
        let before = j.stage
        var moved = j
        moved.stage = stage
        beginMutation(j.id)
        withAnimation(.smooth(duration: 0.25)) { patch(moved) }
        Task { [weak self] in
            guard let self else { return }
            defer { self.endMutation(j.id) }
            do {
                guard let api = self.model?.api else { return }
                self.patch(try await api.moveJob(j.id, stage))
                let undo: (() -> Void)? = (self.moves[stage] ?? []).contains(before) ? { [weak self] in
                    guard let self, let now = self.jobs?.first(where: { $0.id == j.id }) else { return }
                    self.move(now, before)
                } : nil
                self.model?.show("\(j.company): \(stageName(stage))", undo: undo)
            } catch {
                self.patch(j)
                if let msg = self.model?.handleError(error) { self.model?.show(msg) }
            }
        }
    }

    func fill(_ j: Job) {
        var f = j
        f.stage = "filling"
        beginMutation(j.id)
        patch(f)
        Task {
            defer { endMutation(j.id) }
            do {
                guard let api = model?.api else { return }
                patch(try await api.fillJob(j.id))
            } catch {
                patch(j)
                if let msg = model?.handleError(error) { model?.show(msg) }
            }
        }
    }

    func edit(_ j: Job, _ change: [String: Any], optimistic: (inout Job) -> Void) {
        var e = j
        optimistic(&e)
        beginMutation(j.id)
        patch(e)
        Task {
            defer { endMutation(j.id) }
            do {
                guard let api = model?.api else { return }
                patch(try await api.editJob(j.id, change))
            } catch {
                patch(j)
                if let msg = model?.handleError(error) { model?.show(msg) }
            }
        }
    }
}

struct JobsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var store = JobsStore()
    @State private var tab: String = {
        #if DEBUG
        // Simulator testing: `-jobsTab Profile` opens the profile.
        return UserDefaults.standard.string(forKey: "jobsTab") ?? "Pipeline"
        #else
        return "Pipeline"
        #endif
    }()
    @State private var filter = "To apply"
    @State private var query = ""
    @State private var adding: Bool = {
        #if DEBUG
        // Simulator testing: `-sheet addJob` opens the add-job sheet.
        return UserDefaults.standard.string(forKey: "sheet") == "addJob"
        #else
        return false
        #endif
    }()

    private var shown: [Job] {
        let stages = jobFilters.first { $0.label == filter }?.stages ?? []
        let q = query.trimmingCharacters(in: .whitespaces).lowercased()
        return (store.jobs ?? [])
            .filter { (stages.isEmpty || stages.contains($0.stage)) && (q.isEmpty || "\($0.company) \($0.title) \($0.location) \($0.notes)".lowercased().contains(q)) }
            .sorted { ($0.starred ? 0 : 1, $1.found) < ($1.starred ? 0 : 1, $0.found) }
    }

    private var counts: [String: Int] {
        let all = store.jobs ?? []
        return Dictionary(uniqueKeysWithValues: jobFilters.map { f in (f.label, f.stages.isEmpty ? all.count : all.filter { f.stages.contains($0.stage) }.count) })
    }

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.jobsPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Jobs") {
                    if tab == "Pipeline" { RoundButton(icon: "plus", label: "Add job") { adding = true } }
                }
                FilterPills(items: ["Pipeline", "Profile"], selection: $tab)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, -4)
                    .padding(.bottom, 6)
                if tab == "Profile" {
                    ProfileEditor()
                } else {
                    pipeline
                }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .enableInteractivePop()
            .navigationDestination(for: Int.self) { JobDetail(id: $0, store: store) }
            .sheet(isPresented: $adding) {
                AddJob { job, made in
                    adding = false
                    if made { store.jobs?.insert(job, at: 0) }
                    filter = "To apply"
                    model.jobsPath.append(job.id)
                    model.show(made ? "Added \(job.company)" : "\(job.company) is already here")
                }
            }
        }
        .task(id: "\(phase == .active)-\(model.tab == "jobs")-\(tab == "Pipeline" || !model.jobsPath.isEmpty)") {
            store.model = model
            guard phase == .active, model.tab == "jobs", (tab == "Pipeline" || !model.jobsPath.isEmpty) else { return }
            while !Task.isCancelled {
                await store.load()
                try? await Task.sleep(for: .seconds(5))
            }
        }
    }

    private var pipeline: some View {
        VStack(spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                FilterPills(items: jobFilters.map(\.label), selection: $filter, compact: true, counts: counts)
                    .padding(.horizontal, 16)
            }
            .padding(.bottom, 8)
            SearchField(text: $query, prompt: "Search jobs").padding(.horizontal, 16).padding(.bottom, 4)
            List {
                if let e = store.error {
                    ErrorRow(e)
                }
                ForEach(shown) { j in
                    Button { model.jobsPath.append(j.id) } label: { JobRow(job: j, next: store.next(j)) { s in
                        s == "filling" ? store.fill(j) : store.move(j, s)
                    } }
                    .buttonStyle(.plain)
                    .plainRow(top: 10, bottom: 10, horizontal: 20)
                    .swipeActions(edge: .trailing) {
                        if store.next(j).contains("skipped") {
                            Button("Skip", systemImage: "forward") { store.move(j, "skipped") }.tint(.text4)
                        }
                    }
                    .swipeActions(edge: .leading) {
                        if store.next(j).contains("applied") {
                            Button("Applied", systemImage: "checkmark") { store.move(j, "applied") }.tint(.tIndigo)
                        }
                    }
                    .contextMenu {
                        Button(j.starred ? "Unstar" : "Star", systemImage: j.starred ? "star.slash" : "star") {
                            store.edit(j, ["starred": !j.starred]) { $0.starred.toggle() }
                        }
                    }
                }
                if store.jobs != nil && shown.isEmpty {
                    Text(query.isEmpty ? "Nothing here" : "No jobs match").font(.inter(15)).foregroundStyle(Color.text3)
                        .plainRow(top: 24, horizontal: 20)
                }
            }
            .plainList()
            .scrollDismissesKeyboard(.immediately)
            .animation(.smooth(duration: 0.25), value: shown.map { "\($0.id)\($0.stage)\($0.starred)" })
            .refreshable { await store.load() }
        }
    }
}

struct SearchField: View {
    @Binding var text: String
    let prompt: String

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
            TextField("", text: $text, prompt: Text(prompt).foregroundStyle(Color.text4))
                .font(.inter(16)).foregroundStyle(Color.text1)
                .submitLabel(.search)
                .autocorrectionDisabled()
            if !text.isEmpty {
                Button { text = "" } label: { Image(systemName: "xmark.circle.fill").foregroundStyle(Color.text4) }
                    .buttonStyle(.plain)
                    .accessibilityLabel("Clear")
            }
        }
        .padding(.horizontal, 14)
        .frame(height: 40)
        .background(Color.bg2, in: Capsule())
        .overlay(Capsule().strokeBorder(Color.line2))
    }
}

/// A job's stage; a menu of the stages it can go to next.
struct StagePill: View {
    let stage: String
    let next: [String]
    let pick: (String) -> Void

    var body: some View {
        Menu {
            ForEach(next, id: \.self) { s in
                Button(s == "filling" ? "Fill application" : stageName(s)) { pick(s) }
            }
        } label: {
            Pill(text: stageName(stage), tint: .text2) { Circle().fill(stageColor(stage)).frame(width: 7, height: 7).padding(.trailing, 1) }
        }
        .disabled(next.isEmpty)
        .accessibilityLabel("Stage: \(stageName(stage))")
    }
}

struct JobRow: View {
    let job: Job
    let next: [String]
    let pick: (String) -> Void

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    if job.starred {
                        Image(systemName: "star.fill").font(.system(size: 11)).foregroundStyle(Color.tYellow).accessibilityLabel("Starred")
                    }
                    Text(job.company).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                }
                Text(job.title).font(.inter(15)).foregroundStyle(Color.text2).lineLimit(1)
                Text([job.location, job.found.ago].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.inter(14)).foregroundStyle(Color.text4).lineLimit(1)
            }
            Spacer(minLength: 0)
            StagePill(stage: job.stage, next: next, pick: pick)
        }
        .opacity(job.stage == "skipped" ? 0.55 : 1)
        .contentShape(Rectangle())
    }
}

/// Paste a link to a posting.
struct AddJob: View {
    let added: (Job, Bool) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var url = ""
    @State private var title = ""
    @State private var error: String?
    @State private var busy = false
    @FocusState private var focused: Bool

    private var ready: Bool { !busy && !url.trimmingCharacters(in: .whitespaces).isEmpty }

    var body: some View {
        VStack(spacing: 0) {
            SheetHeader(title: "Add job", close: { dismiss() }) {
                Button(action: add) {
                    Image(systemName: "arrow.up").font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(ready ? Color.onSend : Color.text4)
                        .frame(width: 40, height: 40)
                        .background(ready ? Color.sendFill : Color.pop, in: Circle())
                        .overlay(Circle().strokeBorder(ready ? Color.clear : Color.line2))
                }
                .buttonStyle(.plain)
                .disabled(!ready)
                .accessibilityLabel("Add")
            }
            VStack(spacing: 10) {
                field("Link to the posting", $url, keyboard: .URL).focused($focused)
                field("Role (optional)", $title)
                if let error {
                    FormError(error)
                }
            }
            .padding(.horizontal, 20)
            Spacer(minLength: 0)
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.height(250)])
        .onAppear { focused = true }
    }

    private func field(_ prompt: String, _ text: Binding<String>, keyboard: UIKeyboardType = .default) -> some View {
        TextField("", text: text, prompt: Text(prompt).foregroundStyle(Color.text4))
            .font(.inter(16)).foregroundStyle(Color.text1)
            .keyboardType(keyboard)
            .textInputAutocapitalization(keyboard == .URL ? .never : .sentences)
            .autocorrectionDisabled(keyboard == .URL)
            .padding(.horizontal, 14)
            .frame(height: 44)
            .background(Color.bg2, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func add() {
        busy = true
        error = nil
        Task {
            // Every way out clears it, the early return included.
            defer { busy = false }
            do {
                guard let api = model.api else { return }
                let (j, made) = try await api.addJob(url: url.trimmingCharacters(in: .whitespaces), title: title.isEmpty ? nil : title)
                added(j, made)
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
        }
    }
}

/// One job: what to do next, the fill's report, the Workday account, notes and history.
struct JobDetail: View {
    let id: Int
    let store: JobsStore
    @Environment(AppModel.self) private var model
    @State private var history: [JobMove] = []
    @State private var notes = ""
    @State private var account: JobAccount?
    @State private var everything = false
    @FocusState private var editingNotes: Bool

    private var job: Job? { store.jobs?.first { $0.id == id } }

    var body: some View {
        page
            .background { Color.bg.ignoresSafeArea() }
            .toolbar(.hidden, for: .navigationBar)
            .task(id: job?.stage) { await load() }
            .onAppear { notes = job?.notes ?? "" }
            .onChange(of: job?.id) {
                if !editingNotes, notes.isEmpty, let n = job?.notes { notes = n }
            }
            .onChange(of: editingNotes) { saveNotes() }
            .onDisappear { saveNotes(force: true) }
            .sensoryFeedback(.success, trigger: job?.stage ?? "") { _, new in ["review", "applied"].contains(new) }
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            history = try await api.job(id)
        } catch {
            model.handleError(error)
        }
        if let j = job, j.ats == "workday" {
            do {
                let p = try await api.jobProfile()
                account = p.accounts?.first { j.url.contains($0.host) }
            } catch {
                model.handleError(error)
            }
        }
    }

    private func saveNotes(force: Bool = false) {
        guard (force || !editingNotes), let j = job, notes != j.notes else { return }
        let n = notes
        store.edit(j, ["notes": n]) { $0.notes = n }
    }

    private func meta(_ j: Job) -> String {
        let parts: [String] = [j.location, j.ats.isEmpty ? "" : j.ats.capitalized, "Posted \(j.found.ago.lowercased())", j.source == "manual" ? "added by you" : "via \(j.source)"]
        return parts.filter { !$0.isEmpty }.joined(separator: " · ")
    }

    private var page: some View {
        VStack(spacing: 0) {
            PageHeader {
                if let j = job, let u = URL(string: j.url) {
                    HeaderButtons {
                        Link(destination: u) { HeaderIcon(name: "arrow.up.right.square") }.accessibilityLabel("Open posting")
                        Button { store.edit(j, ["starred": !j.starred]) { $0.starred.toggle() } } label: {
                            HeaderIcon(name: j.starred ? "star.fill" : "star")
                        }
                        .accessibilityLabel(j.starred ? "Unstar" : "Star")
                    }
                }
            }
            if let j = job {
                ScrollView { content(j).padding(.horizontal, 20).padding(.bottom, 40) }
                    .scrollDismissesKeyboard(.interactively)
            } else {
                Spacer()
            }
        }
    }

    @ViewBuilder private func content(_ j: Job) -> some View {
        let next = store.next(j)
        VStack(alignment: .leading, spacing: 0) {
            Text(j.company).font(.inter(15, .medium)).foregroundStyle(Color.text3)
            Text(j.title).font(.inter(22, .semibold)).tracking(-0.3).foregroundStyle(Color.text1).padding(.top, 2)
            Text(meta(j))
                .font(.inter(14)).foregroundStyle(Color.text4).padding(.top, 6)
            StagePill(stage: j.stage, next: next) { s in s == "filling" ? store.fill(j) : store.move(j, s) }
                .padding(.top, 14)
            actions(j, next)
            extras(j)
        }
    }

    @ViewBuilder private func actions(_ j: Job, _ next: [String]) -> some View {
            FlowLayout(spacing: 8) {
                if next.contains("filling") {
                    LinearButton(title: j.stage == "review" ? "Fill again" : "Fill application", icon: "wand.and.stars", primary: true) { store.fill(j) }
                }
                if !j.tab.isEmpty && ["review", "fill_failed", "filling"].contains(j.stage) {
                    LinearButton(title: "Take over", icon: "globe") {
                        model.browserTab = j.tab
                        model.tab = "browsers"
                    }
                }
                if next.contains("applied") {
                    LinearButton(title: "Mark applied", icon: "checkmark") { store.move(j, "applied") }
                }
            }
            .padding(.top, 16)
            if j.stage == "filling" {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Filling in the server's browser…").font(.inter(14)).foregroundStyle(Color.text3)
                }
                .padding(.top, 12)
            }
            if !j.fillError.isEmpty {
                HStack(alignment: .top, spacing: 8) {
                    Image(systemName: "exclamationmark.triangle.fill").font(.system(size: 13)).foregroundStyle(Color.tOrange).padding(.top, 2)
                    Text(j.fillError).font(.inter(15)).foregroundStyle(Color.text1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(12)
                .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
                .padding(.top, 16)
            }
    }

    @ViewBuilder private func extras(_ j: Job) -> some View {
            if let r = j.report { report(r) }
            if let a = account {
                head("Workday account")
                HStack(spacing: 12) {
                    Text(a.email).font(.inter(15)).foregroundStyle(Color.text2).lineLimit(1)
                    Spacer(minLength: 0)
                    Button {
                        UIPasteboard.general.string = a.password
                        model.show("Password copied")
                    } label: {
                        Label("Copy password", systemImage: "doc.on.doc").font(.inter(14, .medium)).foregroundStyle(Color.text1)
                    }
                    .buttonStyle(.plain)
                }
            }
            head("Notes")
            TextField("", text: $notes, prompt: Text("Referral, recruiter, deadline…").foregroundStyle(Color.text4), axis: .vertical)
                .font(.inter(16)).foregroundStyle(Color.text1)
                .lineLimit(3...10)
                .focused($editingNotes)
                .padding(12)
                .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
            if !history.isEmpty {
                head("History")
                ForEach(Array(history.reversed().enumerated()), id: \.offset) { _, h in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Circle().fill(stageColor(h.to)).frame(width: 7, height: 7)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(stageName(h.to)).font(.inter(15)).foregroundStyle(Color.text1)
                            if !h.note.isEmpty { Text(h.note).font(.inter(14)).foregroundStyle(Color.text3) }
                        }
                        Spacer(minLength: 0)
                        Text(h.at.ago).font(.inter(14)).foregroundStyle(Color.text4)
                    }
                    .padding(.vertical, 6)
                }
            }
    }

    private func head(_ title: String, _ detail: String? = nil) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(title).font(.inter(14, .medium)).foregroundStyle(Color.text1)
            if let detail { Text(detail).font(.inter(14)).foregroundStyle(Color.text3) }
            Spacer(minLength: 0)
        }
        .padding(.top, 28)
        .padding(.bottom, 8)
    }

    @ViewBuilder private func report(_ r: FillReport) -> some View {
        head("Fill", "\(r.filled) filled" + (r.check > 0 ? " · \(r.check) to check" : "") + (r.needs > 0 ? " · \(r.needs) need you" : ""))
        ForEach(Array(r.attention.enumerated()), id: \.offset) { _, row in
            fillRow(row.label, row.status == "skip" ? "Needs you" : row.status == "failed" ? "Didn't take" : "Check: \(row.value)",
                    color: row.status == "uncertain" ? .tYellow : .tOrange)
        }
        Button {
            withAnimation(.easeOut(duration: 0.2)) { everything.toggle() }
        } label: {
            HStack(spacing: 6) {
                Text("Every field").font(.inter(14, .medium))
                Image(systemName: "chevron.right").font(.system(size: 11, weight: .semibold)).rotationEffect(.degrees(everything ? 90 : 0))
            }
            .foregroundStyle(Color.text3)
            .frame(height: 36)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        if everything {
            ForEach(Array(r.rows.enumerated()), id: \.offset) { _, row in
                fillRow(row.label, row.status == "filled" ? row.value : (row.reason.isEmpty ? row.status : row.reason), color: row.status == "filled" ? .tGreen : .text4)
            }
            .transition(.opacity)
        }
    }

    private func fillRow(_ label: String, _ why: String, color: Color) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Circle().fill(color).frame(width: 6, height: 6)
            Text(label).font(.inter(15)).foregroundStyle(Color.text1).lineLimit(2)
            Spacer(minLength: 8)
            Text(why).font(.inter(14)).foregroundStyle(Color.text3).lineLimit(2).multilineTextAlignment(.trailing)
        }
        .padding(.vertical, 6)
    }
}

/// Lays children out in rows, wrapping when a row is full.
struct FlowLayout: Layout {
    var spacing: CGFloat = 8

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let rows = arrange(proposal.width ?? .infinity, subviews)
        return CGSize(width: proposal.width ?? rows.map(\.width).max() ?? 0, height: rows.last.map { $0.y + $0.height } ?? 0)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for row in arrange(bounds.width, subviews) {
            var x = bounds.minX
            for i in row.items {
                let s = subviews[i].sizeThatFits(.unspecified)
                subviews[i].place(at: CGPoint(x: x, y: bounds.minY + row.y), proposal: ProposedViewSize(s))
                x += s.width + spacing
            }
        }
    }

    private struct Row { var items: [Int] = []; var width: CGFloat = 0; var height: CGFloat = 0; var y: CGFloat = 0 }

    private func arrange(_ width: CGFloat, _ subviews: Subviews) -> [Row] {
        var rows: [Row] = []
        var row = Row()
        for (i, v) in subviews.enumerated() {
            let s = v.sizeThatFits(.unspecified)
            if !row.items.isEmpty && row.width + spacing + s.width > width {
                rows.append(row)
                row = Row(y: row.y + row.height + spacing)
            }
            row.width += (row.items.isEmpty ? 0 : spacing) + s.width
            row.height = max(row.height, s.height)
            row.items.append(i)
        }
        if !row.items.isEmpty { rows.append(row) }
        return rows
    }
}
