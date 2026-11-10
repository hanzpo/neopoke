import SwiftUI
import UIKit

/// Hanz's vault: search, and the folder tree.
struct NotesView: View {
    @Environment(AppModel.self) private var model
    @State private var notes: [Note] = LastSeen.load("notes") ?? []
    @State private var query: String = {
        #if DEBUG
        // Simulator testing: `-search goals` opens on those results.
        return UserDefaults.standard.string(forKey: "search") ?? ""
        #else
        return ""
        #endif
    }()
    @State private var hits: [Hit]?
    @State private var error: String?
    @AppStorage("notes.openFolders") private var openRaw = ""
    @FocusState private var searching: Bool

    private struct Entry: Hashable {
        let path: String
        let name: String
        let depth: Int
        let folder: Bool
    }

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.notesPath) {
            VStack(spacing: 0) {
                ScreenHeader(title: "Notes") {
                    RoundButton(icon: "square.and.pencil", label: "New note") { create() }
                }
                search
                    .padding(.horizontal, 16)
                    .padding(.top, -2)
                    .padding(.bottom, 8)
                List {
                    if let error {
                        Text(error).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(bottom: 8, horizontal: 20)
                    }
                    if let hits {
                        ForEach(hits, id: \.self) { h in
                            Button { model.notesPath.append(h.path) } label: {
                                HStack(alignment: .top, spacing: 12) {
                                    Image(systemName: "doc.text").font(.system(size: 15)).foregroundStyle(Color.text3)
                                        .frame(width: 18, height: 22)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(h.name).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                                        if h.line > 0 {
                                            Text(h.text.trimmingCharacters(in: .whitespaces)).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(2)
                                        }
                                    }
                                    Spacer(minLength: 0)
                                }
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .plainRow(top: 8, bottom: 8, horizontal: 20)
                        }
                    } else {
                        ForEach(entries, id: \.self) { e in
                            Button {
                                if e.folder { toggle(e.path) } else { model.notesPath.append(e.path) }
                            } label: { row(e) }
                                .buttonStyle(.plain)
                                .plainRow(horizontal: 20)
                        }
                    }
                }
                .plainList()
                .scrollDismissesKeyboard(.immediately)
                .refreshable { await load() }
            }
            .background(Color.bg)
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: String.self) { NoteView(path: $0) }
            .task(id: model.notesEpoch) { await load() }
            .task(id: query) {
                let q = query.trimmingCharacters(in: .whitespaces)
                guard !q.isEmpty else { hits = nil; return }
                try? await Task.sleep(for: .milliseconds(150))
                guard !Task.isCancelled else { return }
                let found = (try? await model.api?.searchNotes(q)) ?? []
                if !Task.isCancelled { hits = found }
            }
        }
    }

    private var search: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
            TextField("", text: $query, prompt: Text("Search notes").foregroundStyle(Color.text4))
                .font(.inter(16))
                .foregroundStyle(Color.text1)
                .focused($searching)
                .submitLabel(.search)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
            if !query.isEmpty {
                Button { query = "" } label: {
                    Image(systemName: "xmark.circle.fill").font(.system(size: 15)).foregroundStyle(Color.text4)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Clear")
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 40)
        .background(Color.bg2, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func row(_ e: Entry) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "chevron.right")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Color.text4)
                .rotationEffect(.degrees(open.contains(e.path) ? 90 : 0))
                .frame(width: 12)
                .opacity(e.folder ? 1 : 0)
            Image(systemName: e.folder ? "folder" : "doc.text")
                .font(.system(size: 15))
                .foregroundStyle(Color.text3)
                .frame(width: 20)
            Text(e.name).font(.inter(16)).foregroundStyle(Color.text1).lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.leading, CGFloat(e.depth) * 18)
        .frame(height: 44)
        .contentShape(Rectangle())
    }

    private var open: Set<String> { Set(openRaw.split(separator: "\n").map(String.init)) }

    private func toggle(_ path: String) {
        var s = open
        if s.contains(path) { s.remove(path) } else { s.insert(path) }
        withAnimation(.smooth(duration: 0.2)) { openRaw = s.sorted().joined(separator: "\n") }
    }

    /// The tree flattened to rows: folders first, then notes, only inside open folders.
    private var entries: [Entry] {
        var out: [Entry] = []
        let opened = open
        func walk(_ prefix: String, _ depth: Int) {
            let inside = notes.filter { prefix.isEmpty || $0.path.hasPrefix(prefix + "/") }
            let rest = inside.map { prefix.isEmpty ? $0.path : String($0.path.dropFirst(prefix.count + 1)) }
            let folders = Set(rest.compactMap { $0.contains("/") ? String($0.split(separator: "/")[0]) : nil })
            for f in folders.sorted(by: { $0.localizedStandardCompare($1) == .orderedAscending }) {
                let path = prefix.isEmpty ? f : "\(prefix)/\(f)"
                out.append(Entry(path: path, name: f, depth: depth, folder: true))
                if opened.contains(path) { walk(path, depth + 1) }
            }
            let here = zip(inside, rest).filter { !$0.1.contains("/") }.map(\.0)
            for n in here.sorted(by: { $0.title.localizedStandardCompare($1.title) == .orderedAscending }) {
                out.append(Entry(path: n.path, name: n.title, depth: depth, folder: false))
            }
        }
        walk("", 0)
        return out
    }

    private func load() async {
        guard let api = model.api else { return }
        do {
            let n = try await api.notes()
            notes = n
            LastSeen.save(n, "notes")
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func create() {
        var name = "inbox/Untitled.md"
        var i = 2
        while notes.contains(where: { $0.path == name }) {
            name = "inbox/Untitled \(i).md"
            i += 1
        }
        let path = name
        Task {
            do {
                _ = try await model.api?.saveNote(path, base: "", version: "", text: "# Untitled\n\n")
                await load()
                model.notesPath.append(path)
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}

/// One open note. Saves 1s after typing stops and on leaving, sending what it was based on
/// so the daemon can merge edits made elsewhere.
@MainActor @Observable
final class NoteDoc {
    let path: String
    var loaded = false
    var error: String?
    var state = "Saved"
    var links: [Hit] = []
    private var base = (text: "", version: "")
    private var pending: String?
    private var saving = false
    private var timer: Task<Void, Never>?
    private let api: API?
    @ObservationIgnored weak var view: UITextView?
    @ObservationIgnored var initial = ""

    init(path: String, api: API?) {
        self.path = path
        self.api = api
    }

    var name: String { String(path.split(separator: "/").last ?? "").replacingOccurrences(of: ".md", with: "") }

    func load() async {
        guard let api else { return }
        do {
            let f = try await api.note(path)
            base = (f.text, f.version)
            initial = f.text
            if let view { NoteText.replace(view, with: f.text) }
            loaded = true
        } catch {
            self.error = error.localizedDescription
        }
        links = (try? await api.backlinks(path)) ?? []
    }

    /// The stream says a note changed: take the new text when nothing here is unsaved.
    func reload() async {
        guard let api, loaded, pending == nil, !saving, let f = try? await api.note(path) else { return }
        guard f.version != base.version, pending == nil, !saving else { return }
        base = (f.text, f.version)
        if let view { NoteText.replace(view, with: f.text) }
    }

    func edited(_ text: String) {
        pending = text
        state = "Edited"
        timer?.cancel()
        timer = Task {
            try? await Task.sleep(for: .seconds(1))
            if !Task.isCancelled { await flush() }
        }
    }

    func flush() async {
        guard let api, !saving, let text = pending else { return }
        saving = true
        pending = nil
        state = "Saving…"
        do {
            let s = try await api.saveNote(path, base: base.text, version: base.version, text: text)
            base = (s.text, s.version)
            if s.text != text, pending == nil, let view { NoteText.replace(view, with: s.text) }
            state = pending != nil ? "Edited" : s.merged ? "Merged" : "Saved"
            error = nil
        } catch {
            if pending == nil { pending = text }
            state = "Not saved"
            self.error = error.localizedDescription
        }
        saving = false
        if pending != nil {
            timer = Task {
                try? await Task.sleep(for: .milliseconds(600))
                if !Task.isCancelled { await flush() }
            }
        }
    }

    /// A wikilink's note: the exact path without .md first, then a note whose file name matches.
    func resolve(_ name: String) async -> String? {
        guard let api, let all = try? await api.notes() else { return nil }
        let n = name.trimmingCharacters(in: .whitespaces).lowercased().replacingOccurrences(of: #"\.md$"#, with: "", options: .regularExpression)
        let bare = { (p: String) in p.lowercased().replacingOccurrences(of: #"\.md$"#, with: "", options: .regularExpression) }
        if let hit = all.first(where: { bare($0.path) == n }) { return hit.path }
        let last = String(n.split(separator: "/").last ?? Substring(n))
        return all.first { String(bare($0.path).split(separator: "/").last ?? "") == last }?.path
    }

    func discard() {
        timer?.cancel()
        pending = nil
    }
}

struct NoteView: View {
    let path: String
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    @State private var doc: NoteDoc?
    @State private var renaming = false
    @State private var newName = ""
    @State private var confirmDelete = false
    @State private var showLinks = false

    var body: some View {
        VStack(spacing: 0) {
            PageHeader(title: doc?.name ?? "") {
                if let doc, doc.state != "Saved" {
                    Text(doc.state).font(.inter(13)).foregroundStyle(doc.state == "Not saved" ? Color.tRed : Color.text4)
                        .lineLimit(1)
                }
                HeaderButtons {
                    Menu {
                        Button("Rename", systemImage: "pencil") {
                            newName = doc?.name ?? ""
                            renaming = true
                        }
                        if let doc, !doc.links.isEmpty {
                            Button("Linked from", systemImage: "link") { showLinks = true }
                        }
                        Button("Delete", systemImage: "trash", role: .destructive) { confirmDelete = true }
                    } label: {
                        HeaderIcon(name: "ellipsis")
                    }
                    .accessibilityLabel("More")
                }
            }
            if let e = doc?.error {
                Text(e).font(.inter(14)).foregroundStyle(Color.tRed)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 20).padding(.bottom, 8)
            }
            if let doc {
                NoteText(doc: doc) { name in
                    Task {
                        if let to = await doc.resolve(name) { model.notesPath.append(to) }
                    }
                }
                    .opacity(doc.loaded ? 1 : 0)
                    .ignoresSafeArea(.container, edges: .bottom)
            } else {
                Spacer()
            }
        }
        .background { Color.bg.ignoresSafeArea() }
        .toolbar(.hidden, for: .navigationBar)
        .task {
            if doc == nil {
                let d = NoteDoc(path: path, api: model.api)
                doc = d
                await d.load()
            }
        }
        .onChange(of: model.notesEpoch) { Task { await doc?.reload() } }
        .onChange(of: phase) { if phase != .active { Task { await doc?.flush() } } }
        .onDisappear { if let doc { Task { await doc.flush() } } }
        .alert("Rename note", isPresented: $renaming) {
            TextField("Name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Rename") { rename() }
        }
        .confirmationDialog("Delete \(doc?.name ?? "this note")?", isPresented: $confirmDelete, titleVisibility: .visible) {
            Button("Delete", role: .destructive) { delete() }
        }
        .sheet(isPresented: $showLinks) {
            VStack(spacing: 0) {
                SheetHeader(title: "Linked from", close: { showLinks = false }) { EmptyView() }
                List {
                    ForEach(doc?.links ?? [], id: \.self) { h in
                        Button {
                            showLinks = false
                            model.notesPath.append(h.path)
                        } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(h.name).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
                                Text(h.text.trimmingCharacters(in: .whitespaces)).font(.inter(15)).foregroundStyle(Color.text3).lineLimit(2)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .listRowInsets(EdgeInsets(top: 8, leading: 20, bottom: 8, trailing: 20))
                        .listRowSeparator(.hidden)
                        .listRowBackground(Color.bg1)
                    }
                }
                .listStyle(.plain)
                .scrollContentBackground(.hidden)
            }
            .background(Color.bg1)
            .presentationBackground(Color.bg1)
            .presentationDragIndicator(.hidden)
            .presentationDetents([.medium, .large])
        }
    }

    private func rename() {
        let name = newName.trimmingCharacters(in: .whitespacesAndNewlines).replacingOccurrences(of: ".md", with: "")
        guard !name.isEmpty, let doc else { return }
        let dir = path.contains("/") ? String(path[...path.lastIndex(of: "/")!]) : ""
        let next = "\(dir)\(name).md"
        guard next != path else { return }
        Task {
            await doc.flush()
            do {
                try await model.api?.moveNote(path, to: next)
                if let i = model.notesPath.lastIndex(of: path) { model.notesPath[i] = next }
            } catch {
                doc.error = error.localizedDescription
            }
        }
    }

    private func delete() {
        guard let doc else { return }
        doc.discard()
        Task {
            do {
                try await model.api?.deleteNote(path)
                model.notesPath.removeAll { $0 == path }
            } catch {
                doc.error = error.localizedDescription
            }
        }
    }
}

/// The note's text in a UITextView, styled like the board's editor: real headings, bold,
/// code, wikilinks you tap to open, and quiet fields, block ids and frontmatter.
struct NoteText: UIViewRepresentable {
    let doc: NoteDoc
    let openLink: (String) -> Void

    func makeUIView(context: Context) -> UITextView {
        let v = UITextView()
        v.backgroundColor = UIColor(Color.bg)
        v.tintColor = UIColor(Color.accent)
        v.keyboardAppearance = .dark
        v.alwaysBounceVertical = true
        v.keyboardDismissMode = .interactive
        v.textContainerInset = UIEdgeInsets(top: 8, left: 15, bottom: 120, right: 15)
        v.autocapitalizationType = .sentences
        v.smartDashesType = .no
        v.smartQuotesType = .no
        v.delegate = context.coordinator
        v.typingAttributes = Self.base
        v.attributedText = Self.styled(doc.initial)
        let tap = UITapGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.tapped(_:)))
        tap.delegate = context.coordinator
        v.addGestureRecognizer(tap)
        let hold = UILongPressGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.held(_:)))
        hold.delegate = context.coordinator
        v.addGestureRecognizer(hold)
        doc.view = v
        return v
    }

    func updateUIView(_ v: UITextView, context: Context) {
        context.coordinator.openLink = openLink
    }

    func makeCoordinator() -> Coordinator { Coordinator(doc: doc, openLink: openLink) }

    final class Coordinator: NSObject, UITextViewDelegate, UIGestureRecognizerDelegate {
        let doc: NoteDoc
        var openLink: (String) -> Void
        private var linkTapped = false

        init(doc: NoteDoc, openLink: @escaping (String) -> Void) {
            self.doc = doc
            self.openLink = openLink
        }

        func textViewDidChange(_ v: UITextView) {
            NoteText.restyle(v)
            MainActor.assumeIsolated { doc.edited(v.text) }
        }

        func textViewShouldBeginEditing(_ v: UITextView) -> Bool {
            defer { linkTapped = false }
            return !linkTapped
        }

        func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool { true }

        func gestureRecognizerShouldBegin(_ g: UIGestureRecognizer) -> Bool {
            guard let v = g.view as? UITextView, link(in: v, at: g.location(in: v)) != nil else { return false }
            if g is UITapGestureRecognizer {
                guard !v.isFirstResponder else { return false }
                linkTapped = true
            }
            return true
        }

        @objc func tapped(_ g: UITapGestureRecognizer) {
            guard let v = g.view as? UITextView, let name = link(in: v, at: g.location(in: v)) else { return }
            linkTapped = false
            openLink(name)
        }

        @objc func held(_ g: UILongPressGestureRecognizer) {
            guard g.state == .began, let v = g.view as? UITextView, let name = link(in: v, at: g.location(in: v)) else { return }
            openLink(name)
        }

        private func link(in v: UITextView, at point: CGPoint) -> String? {
            guard let pos = v.closestPosition(to: point) else { return nil }
            let i = v.offset(from: v.beginningOfDocument, to: pos)
            let storage = v.textStorage
            for at in [i, i - 1] where at >= 0 && at < storage.length {
                guard let name = storage.attribute(NoteText.wikiKey, at: at, effectiveRange: nil) as? String else { continue }
                if let r = v.textRange(from: v.position(from: v.beginningOfDocument, offset: at) ?? pos, to: v.position(from: v.beginningOfDocument, offset: at + 1) ?? pos),
                   v.firstRect(for: r).insetBy(dx: -6, dy: -6).contains(point) {
                    return name
                }
            }
            return nil
        }
    }

    static let wikiKey = NSAttributedString.Key("noteWikilink")
    private static let size: CGFloat = 16
    private static let codeBg = UIColor.white.withAlphaComponent(0.03)

    private static let base: [NSAttributedString.Key: Any] = {
        let p = NSMutableParagraphStyle()
        p.lineSpacing = 5
        return [.font: UIFont.inter(size), .foregroundColor: UIColor(Color.text2), .paragraphStyle: p]
    }()

    private static let codeLine: [NSAttributedString.Key: Any] = [
        .font: UIFont.monospacedSystemFont(ofSize: 14, weight: .regular),
        .foregroundColor: UIColor(Color.text1),
        .backgroundColor: codeBg,
    ]

    private static let front: [NSAttributedString.Key: Any] = [
        .font: UIFont.monospacedSystemFont(ofSize: 12, weight: .regular),
        .foregroundColor: UIColor(Color.text4),
    ]

    private static func rx(_ p: String) -> NSRegularExpression { try! NSRegularExpression(pattern: p) }
    private static let heading = rx(#"^(#{1,6})\s"#)
    private static let listMark = rx(#"^\s*(?:[-*+]|\d+[.)])\s"#)
    private static let task = rx(#"^(\s*[-*+] )\[([ xX])\]"#)
    private static let bold = rx(#"\*\*[^*\n]+\*\*"#)
    private static let code = rx(#"`[^`\n]+`"#)
    private static let wiki = rx(#"\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|[^\]]*)?\]\]"#)
    private static let meta = rx(#"\[[a-z][\w-]*:: [^\]]*\]|\s\^[a-z0-9-]+$"#)

    static func styled(_ text: String) -> NSAttributedString {
        let s = NSMutableAttributedString(string: text, attributes: base)
        apply(s)
        return s
    }

    private static func apply(_ s: NSMutableAttributedString) {
        let ns = s.string as NSString
        var lines: [(range: NSRange, enclosing: NSRange)] = []
        ns.enumerateSubstrings(in: NSRange(location: 0, length: ns.length), options: [.byLines, .substringNotRequired]) { _, r, e, _ in
            lines.append((r, e))
        }
        var frontEnd = -1
        if lines.count > 1, ns.substring(with: lines[0].range).trimmingCharacters(in: .whitespaces) == "---" {
            for i in 1..<min(lines.count, 60) where ns.substring(with: lines[i].range).trimmingCharacters(in: .whitespaces) == "---" {
                frontEnd = i
                break
            }
        }
        var fence = false
        for (n, (r, e)) in lines.enumerated() {
            let line = ns.substring(with: r)
            if n <= frontEnd {
                s.addAttributes(front, range: e)
                continue
            }
            if line.trimmingCharacters(in: .whitespaces).hasPrefix("```") {
                fence.toggle()
                s.addAttributes(codeLine, range: e)
                continue
            }
            if fence {
                s.addAttributes(codeLine, range: e)
                continue
            }
            let local = NSRange(location: 0, length: r.length)
            func at(_ x: NSRange) -> NSRange { NSRange(location: r.location + x.location, length: x.length) }
            var lineSize = size
            if let h = heading.firstMatch(in: line, range: local) {
                let level = h.range(at: 1).length
                lineSize = size * ([1.6, 1.3, 1.1][safe: level - 1] ?? 1)
                s.addAttributes([.font: UIFont.inter(lineSize, .semibold), .foregroundColor: UIColor(Color.text1)], range: r)
                s.addAttribute(.foregroundColor, value: UIColor(Color.text4), range: at(h.range(at: 1)))
            } else if let m = listMark.firstMatch(in: line, range: local) {
                s.addAttribute(.foregroundColor, value: UIColor(Color.text3), range: at(m.range))
            }
            if let t = task.firstMatch(in: line, range: local), t.range(at: 2).length == 1, (line as NSString).substring(with: t.range(at: 2)) != " " {
                var from = t.range.location + t.range.length
                if from < r.length, (line as NSString).character(at: from) == 32 { from += 1 }
                s.addAttributes([.foregroundColor: UIColor(Color.text3), .strikethroughStyle: NSUnderlineStyle.single.rawValue,
                                 .strikethroughColor: UIColor(Color.text3)],
                                range: at(NSRange(location: from, length: r.length - from)))
            }
            for m in bold.matches(in: line, range: local) {
                s.addAttributes([.font: UIFont.inter(lineSize, .semibold), .foregroundColor: UIColor(Color.text1)], range: at(m.range))
            }
            for m in code.matches(in: line, range: local) {
                s.addAttributes([.font: UIFont.monospacedSystemFont(ofSize: lineSize * 0.88, weight: .regular),
                                 .foregroundColor: UIColor(Color.text1), .backgroundColor: codeBg], range: at(m.range))
            }
            for m in meta.matches(in: line, range: local) {
                s.addAttributes([.font: UIFont.inter(13), .foregroundColor: UIColor(Color.text4)], range: at(m.range))
            }
            for m in wiki.matches(in: line, range: local) {
                let name = (line as NSString).substring(with: m.range(at: 1))
                s.addAttributes([.foregroundColor: UIColor(Color.link), wikiKey: name], range: at(m.range))
            }
        }
    }

    static func restyle(_ v: UITextView) {
        let storage = v.textStorage
        let sel = v.selectedRange
        storage.beginEditing()
        storage.setAttributes(base, range: NSRange(location: 0, length: storage.length))
        apply(storage)
        storage.endEditing()
        v.selectedRange = sel
        v.typingAttributes = base
    }

    /// Puts new text in place, changing only what differs so the cursor stays where it was.
    static func replace(_ v: UITextView, with text: String) {
        let old = v.text as NSString
        let new = text as NSString
        guard old != new else { return }
        var prefix = 0
        let maxPrefix = min(old.length, new.length)
        while prefix < maxPrefix && old.character(at: prefix) == new.character(at: prefix) { prefix += 1 }
        var suffix = 0
        while suffix < maxPrefix - prefix && old.character(at: old.length - 1 - suffix) == new.character(at: new.length - 1 - suffix) { suffix += 1 }
        let range = NSRange(location: prefix, length: old.length - prefix - suffix)
        let insert = new.substring(with: NSRange(location: prefix, length: new.length - prefix - suffix))
        var sel = v.selectedRange
        v.textStorage.replaceCharacters(in: range, with: insert)
        let delta = new.length - old.length
        if sel.location >= NSMaxRange(range) {
            sel.location += delta
        } else if sel.location > range.location {
            sel.location = min(sel.location, range.location + (insert as NSString).length)
            sel.length = 0
        }
        sel.location = max(0, min(sel.location, new.length))
        sel.length = min(sel.length, new.length - sel.location)
        restyle(v)
        v.selectedRange = sel
    }
}

extension Array {
    subscript(safe i: Int) -> Element? { indices.contains(i) ? self[i] : nil }
}
