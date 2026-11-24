#if DEBUG
import Foundation

/// Simulator testing: `-demo YES` answers every API call with sample data, so each screen
/// can be looked at without a daemon.
enum Demo {
    static let on = UserDefaults.standard.bool(forKey: "demo")

    private static func ago(_ minutes: Double) -> String {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.string(from: Date().addingTimeInterval(-minutes * 60))
    }

    private static func day(_ days: Int) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd"
        return f.string(from: Date().addingTimeInterval(Double(days) * 86400))
    }

    /// Today at `hour`:`minute` plus `days`, as an ISO timestamp.
    private static func at(_ days: Int, _ hour: Int, _ minute: Int = 0) -> String {
        let cal = Calendar.current
        let d = cal.date(bySettingHour: hour, minute: minute, second: 0, of: Date().addingTimeInterval(Double(days) * 86400)) ?? Date()
        return ISO8601DateFormatter().string(from: d)
    }

    private static func query(_ path: String, _ key: String) -> String {
        URLComponents(string: "x:/" + path)?.queryItems?.first { $0.name == key }?.value ?? ""
    }

    static func response(_ method: String, _ path: String, _ req: [String: Any] = [:]) -> Data {
        let route = path.split(separator: "?").first.map(String.init) ?? path
        let parts = route.split(separator: "/").map(String.init)
        let body: Any
        if let b = more(method, parts, req) {
            body = b
        } else if ["todos", "notes", "today", "inbox"].contains(parts.dropFirst().first ?? "") {
            body = life(method, parts, path, req)
        } else if method == "POST" {
            switch parts.last {
            case "message", "shell", "keys", "dev", "stop", "close", "remove-worktree": body = ["message": "Sent."]
            case "hide-finished": body = ["hidden": 0]
            case "tasks", "start", "edit": body = tasks[0]
            case "delete": body = ["ok": true]
            default: body = ["ok": true]
            }
        } else {
            switch (parts.dropFirst().first, parts.count) {
            case ("tasks", 2): body = tasks
            case ("tasks", 3): body = ["events": events]
            case ("tasks", 4) where parts.last == "transcript": body = transcript
            case ("tasks", 4): body = ["screen": path.hasSuffix("pane=0") ? screen : path.hasSuffix("pane=1") ? shell : ""]
            case ("usage", _): body = usage
            case ("agents", _): body = agents
            case ("channels", _): body = channels
            case ("chat", _): body = path.contains("main") ? chat : feed
            default: body = [String: Any]()
            }
        }
        return (try? JSONSerialization.data(withJSONObject: body)) ?? Data()
    }

    // MARK: Tasks, notes and today

    nonisolated(unsafe) private static var headings = ["now", "this term", "later"]
    nonisolated(unsafe) private static var archived: Set<String> = []
    nonisolated(unsafe) private static var snapshots: [String: [[String: Any]]] = [:]
    nonisolated(unsafe) private static var edits = 0

    nonisolated(unsafe) private static var todoItems: [[String: Any]] = [
        ["line": 6, "text": "Finish CS 241 assignment 5", "done": false, "fields": ["due": day(-1)], "heading": ["now"]],
        ["line": 7, "text": "Study for the STAT 231 midterm", "done": false, "fields": ["due": day(1)], "heading": ["now"]],
        ["line": 8, "id": "k3f9", "text": "Fix calendar events losing their end time", "done": false, "fields": ["agent": "47"], "heading": ["now"]],
        ["line": 9, "text": "Reply to Maya about Friday dinner", "done": false, "fields": [String: String](), "heading": ["now"]],
        ["line": 10, "text": "Renew the bus pass", "done": true, "fields": ["due": day(-2)], "heading": ["now"]],
        ["line": 13, "text": "Finish reading DDIA chapter 7", "done": false, "fields": ["due": day(6)], "heading": ["this term"]],
        ["line": 14, "text": "Build a small GPT and train it on Paul Graham's essays", "done": false, "fields": [String: String](), "heading": ["this term"]],
        ["line": 20, "text": "Write the tokenizer", "done": true, "fields": [String: String](), "heading": ["this term"], "indent": 2],
        ["line": 21, "text": "Train on a laptop GPU", "done": false, "fields": [String: String](), "heading": ["this term"], "indent": 2],
        ["line": 15, "text": "Book the dentist", "done": true, "fields": [String: String](), "heading": ["this term"]],
        ["line": 18, "text": "Apply to TreeHacks", "done": false, "fields": ["due": day(20)], "heading": ["later"]],
        ["line": 19, "text": "Update the website with a blog and project gallery", "done": false, "fields": [String: String](), "heading": ["later"]],
    ]

    nonisolated(unsafe) private static var noteTexts: [String: String] = [
        "goals.md": "# Goals\n\nShip the life manager on the phone.\nRun three times a week.\n",
        "areas/school/cs 241.md": """
        # CS 241

        Foundations of **sequential programs**.

        ## Dates

        - Midterm: Oct 30, 7pm, MC 2066
        - Assignments due Fridays at 5pm
        - Late policy: 2 slip days per term

        ### Tools

        Run `wlp4scan` on each test first.

        ```
        ./wlp4scan < input.wlp4 > tokens
        ```

        See [[goals]] for targets.
        """,
        "areas/school/stat 231.md": "# STAT 231\n\nMidterm covers chapters 1 to 4.\n",
        "areas/health.md": "# Health\n\nRun Monday, Wednesday, Friday. See [[goals]].\n",
        "inbox/ideas.md": "# Ideas\n\nA weekly digest of merged pull requests.\n",
        "projects/neopoke.md": "# neopoke\n\nThe daemon, the board and the iOS app.\n",
    ]

    private static func todoTask(_ t: [String: Any]) -> [String: Any] {
        var t = t
        t["path"] = "to do.md"
        t["indent"] = t["indent"] ?? 0
        if let a = (t["fields"] as? [String: String])?["agent"], let n = Int(a), let task = tasks.first(where: { $0["id"] as? Int == n }) {
            t["task"] = ["id": n, "status": task["status"]!, "kind": task["kind"]!, "title": task["title"] ?? NSNull(), "progress": task["progress"] ?? NSNull()]
        }
        return t
    }

    /// to do.md as the demo's items stand, remembered so a save of this text restores them.
    private static func todoText() -> String {
        var out = "---\ntype: todo\n---\n"
        for h in headings + Set(todoItems.compactMap { ($0["heading"] as? [String])?.last }).subtracting(headings).sorted() {
            out += "\n## \(h)\n\n"
            for t in todoItems where (t["heading"] as? [String])?.last == h {
                let pad = String(repeating: " ", count: t["indent"] as? Int ?? 0)
                let fields = (t["fields"] as? [String: String] ?? [:]).sorted { $0.key < $1.key }.map { " [\($0.key):: \($0.value)]" }.joined()
                let id = (t["id"] as? String).map { " ^\($0)" } ?? ""
                out += "\(pad)- [\(t["done"] as? Bool == true ? "x" : " ")] \(t["text"] as? String ?? "")\(fields)\(id)\n"
            }
        }
        snapshots[out] = todoItems
        return out
    }

    /// The todo at `i` and the lines indented under it.
    private static func block(_ i: Int) -> Range<Int> {
        let base = todoItems[i]["indent"] as? Int ?? 0
        var e = i + 1
        while e < todoItems.count, (todoItems[e]["indent"] as? Int ?? 0) > base { e += 1 }
        return i..<e
    }

    private static func findTodo(_ target: String) -> Int? {
        if target.hasPrefix("^") { return todoItems.firstIndex { $0["id"] as? String == String(target.dropFirst()) } }
        return todoItems.firstIndex { $0["line"] as? Int == Int(target) }
    }

    private static func life(_ method: String, _ parts: [String], _ path: String, _ req: [String: Any]) -> Any {
        switch (method, parts.dropFirst().joined(separator: "/")) {
        case ("GET", "today"):
            let soon = day(3)
            let todos = todoItems.filter { t in
                guard t["done"] as? Bool == false else { return false }
                let due = (t["fields"] as? [String: String])?["due"] ?? ""
                return (!due.isEmpty && due <= soon) || (t["heading"] as? [String])?.last == headings[0]
            }
            return [
                "name": "Hanz",
                "can_archive": UserDefaults.standard.bool(forKey: "canArchive"),
                "waiting": tasks.filter { ["blocked", "awaiting"].contains($0["status"] as? String ?? "") },
                "todos": todos.map(todoTask),
                "events": [
                    ["id": "e1", "summary": "CS 241 lecture", "start": ago(-50), "end": ago(-130), "allDay": false, "location": "MC 2066", "link": "https://calendar.google.com"],
                    ["id": "e2", "summary": "Gym", "start": ago(-180), "end": ago(-240), "allDay": false, "location": "", "link": ""],
                    ["id": "e3", "summary": "Reading week", "start": day(1), "end": day(2), "allDay": true, "location": "", "link": ""],
                    ["id": "e4", "summary": "Dentist, Dr. Lam", "start": at(1, 13), "end": at(1, 14), "allDay": false, "location": "88 King St", "link": ""],
                    ["id": "e5", "summary": "Dinner with Maya", "start": at(1, 18), "end": at(1, 20), "allDay": false, "location": "Kissa Tanto", "link": ""],
                ],
                "deadlines": [
                    ["course": "CS 241", "kind": "assignment", "title": "Assignment 5", "due": at(1, 17), "url": "https://learn.uwaterloo.ca"],
                    ["course": "ECON 371", "kind": "quiz", "title": "Problem set 4", "due": at(4, 23, 59), "url": ""],
                ],
                "inbox": [
                    ["id": "18f2a", "from": "\"Air Canada\" <noreply@aircanada.ca>", "subject": "Your receipt for AC 8131", "snippet": "", "received": ago(90)],
                    ["id": "18f2b", "from": "Maya Chen <maya@example.com>", "subject": "Friday?", "snippet": "", "received": ago(30)],
                ].filter { !archived.contains($0["id"]!) },
            ]
        case ("GET", "todos"):
            return ["path": "to do.md", "version": "v\(edits)", "items": todoItems.map(todoTask), "headings": headings]
        case ("POST", "todos/move"):
            edits += 1
            guard let i = findTodo(req["target"] as? String ?? "") else { return ["error": "not found"] }
            let r = block(i)
            var moved = Array(todoItems[r])
            let base = moved[0]["indent"] as? Int ?? 0
            todoItems.removeSubrange(r)
            let list: String
            var at: Int
            if let b = req["before"] as? String, let j = findTodo(b) {
                at = j
                list = (todoItems[j]["heading"] as? [String])?.last ?? ""
            } else {
                list = req["list"] as? String ?? ""
                at = todoItems.lastIndex { ($0["heading"] as? [String])?.last == list }.map { $0 + 1 } ?? todoItems.count
            }
            for k in moved.indices {
                moved[k]["heading"] = [list]
                moved[k]["indent"] = (moved[k]["indent"] as? Int ?? 0) - base
            }
            todoItems.insert(contentsOf: moved, at: at)
            return ["ok": true]
        case ("POST", "todos/lists"):
            edits += 1
            let name = req["name"] as? String ?? ""
            switch req["op"] as? String {
            case "add":
                headings.append(name)
            case "rename":
                let to = req["to"] as? String ?? name
                headings = headings.map { $0 == name ? to : $0 }
                for k in todoItems.indices where (todoItems[k]["heading"] as? [String])?.last == name { todoItems[k]["heading"] = [to] }
            case "delete":
                headings.removeAll { $0 == name }
                todoItems.removeAll { ($0["heading"] as? [String])?.last == name }
            case "move":
                headings.removeAll { $0 == name }
                let before = req["before"] as? String ?? ""
                headings.insert(name, at: headings.firstIndex(of: before) ?? headings.count)
            default: break
            }
            return ["headings": headings]
        case ("POST", "inbox/archive"):
            archived.insert(req["id"] as? String ?? "")
            return ["dismissed": true, "archived": false]
        case ("POST", "todos"):
            let line = (todoItems.compactMap { $0["line"] as? Int }.max() ?? 0) + 1
            let under = req["under"] as? String ?? headings[0]
            let t: [String: Any] = ["line": line, "text": req["text"] as? String ?? "", "done": false, "fields": req["fields"] as? [String: String] ?? [:], "heading": [under]]
            let at = todoItems.lastIndex { ($0["heading"] as? [String])?.last == under }.map { $0 + 1 } ?? todoItems.count
            todoItems.insert(t, at: at)
            return todoTask(t)
        case ("POST", "todos/edit"):
            edits += 1
            guard let i = findTodo(req["target"] as? String ?? "") else { return ["ok": true] }
            if req["tick"] as? Bool == true { todoItems[i]["done"] = true }
            if req["untick"] as? Bool == true { todoItems[i]["done"] = false }
            if let text = req["text"] as? String { todoItems[i]["text"] = text }
            if let f = req["fields"] as? [String: String] {
                var fields = todoItems[i]["fields"] as? [String: String] ?? [:]
                for (k, v) in f { fields[k] = v.isEmpty ? nil : v }
                todoItems[i]["fields"] = fields
            }
            if let h = req["move_under"] as? String {
                if !headings.contains(h) { headings.append(h) }
                var t = todoItems.remove(at: i)
                t["heading"] = [h]
                let at = todoItems.lastIndex { ($0["heading"] as? [String])?.last == h }.map { $0 + 1 } ?? todoItems.count
                todoItems.insert(t, at: at)
                return todoTask(t)
            }
            if req["delete"] as? Bool == true {
                todoItems.remove(at: i)
                return ["ok": true]
            }
            return todoTask(todoItems[i])
        case ("POST", "todos/run"):
            guard let i = findTodo(req["target"] as? String ?? "") else { return ["error": "gone"] }
            var fields = todoItems[i]["fields"] as? [String: String] ?? [:]
            fields["agent"] = "53"
            todoItems[i]["fields"] = fields
            return ["task": tasks[0], "todo": todoTask(todoItems[i])]
        case ("GET", "notes"):
            return (noteTexts.keys + ["to do.md"]).sorted().map { p in
                ["path": p, "title": String(p.split(separator: "/").last!).replacingOccurrences(of: ".md", with: ""), "mtime": 0, "size": (noteTexts[p] ?? "").utf8.count] as [String: Any]
            }
        case ("GET", "notes/file"):
            let p = query(path, "path")
            let text = p == "to do.md" ? todoText() : noteTexts[p] ?? ""
            return ["path": p, "text": text, "version": "v\(text.hashValue)", "mtime": 0]
        case ("POST", "notes/file"):
            let p = req["path"] as? String ?? ""
            let text = req["text"] as? String ?? ""
            if p == "to do.md" {
                edits += 1
                if let items = snapshots[text] { todoItems = items }
            } else {
                noteTexts[p] = text
            }
            return ["path": p, "text": text, "version": "v\(text.hashValue)", "mtime": 0, "merged": false]
        case ("GET", "notes/search"):
            let q = query(path, "q").lowercased()
            return noteTexts.keys.sorted().flatMap { p -> [[String: Any]] in
                var hits: [[String: Any]] = []
                if p.lowercased().contains(q) { hits.append(["path": p, "line": 0, "text": p]) }
                for (i, l) in noteTexts[p]!.split(separator: "\n", omittingEmptySubsequences: false).enumerated() where l.lowercased().contains(q) {
                    hits.append(["path": p, "line": i + 1, "text": String(l)])
                }
                return hits
            }
        case ("GET", "notes/backlinks"):
            let name = String(query(path, "path").split(separator: "/").last ?? "").replacingOccurrences(of: ".md", with: "")
            return noteTexts.keys.sorted().flatMap { p -> [[String: Any]] in
                noteTexts[p]!.split(separator: "\n").enumerated().filter { $0.element.contains("[[\(name)]]") }
                    .map { ["path": p, "line": $0.offset + 1, "text": String($0.element)] }
            }
        case ("POST", "notes/move"):
            let from = req["from"] as? String ?? "", to = req["to"] as? String ?? ""
            noteTexts[to] = noteTexts.removeValue(forKey: from)
            return ["path": to]
        case ("POST", "notes/delete"):
            noteTexts.removeValue(forKey: req["path"] as? String ?? "")
            return ["ok": true]
        default:
            return [String: Any]()
        }
    }

    /// What the demo stream pushes, each after a delay in seconds.
    static var stream: [(Double, Data)] {
        var running = tasks.first { $0["id"] as? Int == 49 } ?? [:]
        running["progress"] = "Taking screenshots in the simulator"
        let frames: [(Double, [String: Any])] = [
            (0.2, ["type": "hello"]),
            (1.5, ["type": "line", "id": 49, "line": "Building for the simulator"]),
            (4, ["type": "tasks", "tasks": [running]]),
        ]
        return frames.map { ($0.0, (try? JSONSerialization.data(withJSONObject: $0.1)) ?? Data()) }
    }

    private static let agents: [[String: Any]] = [
        ["id": "claude", "name": "Claude", "default": true],
        ["id": "codex", "name": "Codex", "default": false],
        ["id": "opencode", "name": "OpenCode", "default": false],
    ]

    private static var tasks: [[String: Any]] {
        [
            [
                "id": 48, "kind": "durable", "status": "blocked", "hidden": 0, "host": "ec2", "agent": "claude", "agent_name": "Claude",
                "title": "Move the board's sign-in to passkeys",
                "goal": "Replace the Google sign-in on the board with passkeys, and keep the pairing flow for the phone working.",
                "cwd": "/home/ubuntu/projects/neopoke", "window": "task-48",
                "progress": "waiting on Hanz: Keep Google as a fallback for the first week, or switch over in one go?",
                "created_at": ago(95), "started_at": ago(94), "attach": "ssh neopoke -t tmux attach -t task-48",
            ],
            [
                "id": 47, "kind": "durable", "status": "awaiting", "hidden": 0, "host": "ec2", "agent": "claude", "agent_name": "Claude",
                "title": "Fix calendar events losing their end time",
                "goal": "Calendar events lose their end time when the kind changes from timed to all-day and back. Find out why and fix it.",
                "context": "Hanz noticed the dentist appointment showing as all-day after editing it twice.",
                "cwd": "/home/ubuntu/projects/neopoke", "window": "task-47",
                "result": "Patched start and end with explicit nulls when the kind changes. Tests pass and the PR is open.",
                "created_at": ago(190), "started_at": ago(188), "attach": "ssh neopoke -t tmux attach -t task-47",
                "pr": [
                    "url": "https://github.com/hanzpo/neopoke/pull/212", "repo": "hanzpo/neopoke", "number": 212,
                    "title": "fix(calendar): patch start and end with explicit nulls", "state": "open", "checks": "passing",
                    "branch": "fix/calendar-kind-change",
                ],
            ],
            [
                "id": 49, "kind": "durable", "status": "running", "hidden": 0, "host": "mac", "agent": "codex", "agent_name": "Codex",
                "title": "Restyle the iOS app to match Linear",
                "goal": "Restyle the iOS app so it looks like Linear Mobile.",
                "cwd": "~/projects/neopoke/apps/ios", "window": "task-49",
                "progress": "Building for the simulator", "created_at": ago(12), "started_at": ago(11),
                "attach": "tmux attach -t task-49",
            ],
            [
                "id": 50, "kind": "durable", "status": "queued", "hidden": 0, "host": "ec2", "agent": "claude", "agent_name": "Claude",
                "title": "Add a weekly digest of merged pull requests",
                "goal": "Every Monday, post a digest of last week's merged pull requests to the inbox channel.",
                "created_at": ago(3),
            ],
            [
                "id": 44, "kind": "durable", "status": "done", "hidden": 0, "host": "ec2", "agent": "claude", "agent_name": "Claude",
                "title": "Port the daemon's recipes to Go",
                "goal": "Port the recipes to Go.", "cwd": "/home/ubuntu/projects/neopoke/daemon",
                "result": "All eleven recipes run from the Go binary.",
                "created_at": ago(1500), "started_at": ago(1499), "finished_at": ago(1320),
                "pr": [
                    "url": "https://github.com/hanzpo/neopoke/pull/205", "repo": "hanzpo/neopoke", "number": 205,
                    "title": "feat(daemon): run recipes from Go", "state": "merged", "checks": "passing", "branch": "go-recipes",
                ],
            ],
            [
                "id": 43, "kind": "durable", "status": "failed", "hidden": 0, "host": "ec2", "agent": "opencode", "agent_name": "OpenCode",
                "title": "Upgrade the scraper to Playwright 2",
                "goal": "Upgrade the scraper.", "cwd": "/home/ubuntu/projects/scrapers",
                "error": "The agent's window closed before it finished.",
                "created_at": ago(2950), "started_at": ago(2949), "finished_at": ago(2900),
            ],
            [
                "id": 41, "kind": "durable", "status": "stopped", "hidden": 0, "host": "mac", "agent": "claude", "agent_name": "Claude",
                "title": "Try a smaller model for titles",
                "goal": "Try a smaller model for titles.",
                "created_at": ago(4400), "started_at": ago(4399), "finished_at": ago(4380),
            ],
            [
                "id": 54, "kind": "durable", "status": "blocked", "hidden": 0, "host": "ec2", "agent": "claude", "agent_name": "Claude",
                "title": "Add a dark mode toggle to the board",
                "goal": "Add a theme setting to the board: system, dark or light.",
                "cwd": "/home/ubuntu/projects/neopoke", "window": "task-54",
                "progress": "waiting on Hanz: Claude is logged out on the server. Sign it in again, then tell it to carry on.",
                "created_at": ago(40), "started_at": ago(39), "attach": "ssh neopoke -t tmux attach -t task-54",
            ],
            [
                "id": 52, "kind": "ephemeral", "status": "blocked", "hidden": 0,
                "title": "Book a table for Friday",
                "goal": "Book a table for four on Friday evening.",
                "progress": "waiting on Hanz: 7:00 or 8:30? Both are free at Kissa Tanto.",
                "created_at": ago(6), "started_at": ago(6),
            ],
            [
                "id": 53, "kind": "ephemeral", "status": "running", "hidden": 0,
                "title": "Compare flight prices to Tokyo in March",
                "goal": "Compare flight prices to Tokyo in March.",
                "progress": "Checking the second week of March", "created_at": ago(2), "started_at": ago(2),
            ],
            [
                "id": 51, "kind": "ephemeral", "status": "done", "hidden": 0,
                "title": "Find the ECON 371 midterm room",
                "goal": "Where is the ECON 371 midterm?",
                "result": "Buchanan A101, Thursday at 6:30 PM.",
                "created_at": ago(240), "started_at": ago(240), "finished_at": ago(238),
            ],
            [
                "id": 46, "kind": "ephemeral", "status": "failed", "hidden": 0,
                "title": "Summarize yesterday's error log",
                "goal": "Summarize yesterday's error log.",
                "error": "Timed out after 5 minutes.",
                "created_at": ago(1300), "started_at": ago(1300), "finished_at": ago(1295),
            ],
        ]
    }

    private static var events: [[String: Any]] {
        [
            ["id": 1, "ts": ago(190), "kind": "created", "text": "Created from the chat"],
            ["id": 2, "ts": ago(188), "kind": "started", "text": "Claude started on EC2"],
            ["id": 3, "ts": ago(150), "kind": "pr", "text": "Opened pull request #212"],
            ["id": 4, "ts": ago(141), "kind": "awaiting", "text": "Finished its turn"],
        ]
    }

    private static var transcript: [[String: Any]] {
        [
            ["ts": ago(188), "role": "user", "kind": "text", "text": "Calendar events lose their end time when the kind changes from timed to all-day and back. Find out why and fix it."],
            ["ts": ago(187), "role": "assistant", "kind": "thinking", "text": "The patch probably drops null fields."],
            ["ts": ago(187), "role": "assistant", "kind": "tool", "text": "Grep kind.*all_day"],
            ["ts": ago(186), "role": "assistant", "kind": "tool", "text": "Read daemon/calendar/patch.go"],
            ["ts": ago(185), "role": "assistant", "kind": "tool", "text": "Edit daemon/calendar/patch.go"],
            ["ts": ago(184), "role": "assistant", "kind": "tool", "text": "Bash go test ./calendar/..."],
            ["ts": ago(150), "role": "assistant", "kind": "text", "model": "claude-opus-5-5",
             "text": "Found it. The patch left out **start** and **end** when they were empty, so Google kept the old values.\n\nI now send explicit nulls when the kind changes, in `patch.go`. Tests pass and the pull request is open."],
            ["ts": ago(143), "role": "user", "kind": "text", "text": "Does it cover recurring events too?"],
            ["ts": ago(141), "role": "assistant", "kind": "text", "model": "claude-opus-5-5",
             "text": "Yes. Recurring events go through the same patch, and I added a test for a weekly one."],
        ]
    }

    private static let screen = """
    ● Found it. The patch left out start and end
      when they were empty.

    ● Update(daemon/calendar/patch.go)
      ⎿  Updated patch.go with 4 additions
         41 +  if kindChanged {
         42 +      body["start"] = nil
         43 +      body["end"] = nil
         44 +  }

    ● Bash(go test ./calendar/...)
      ⎿  ok   daemon/calendar   0.412s

    ● Yes. Recurring events go through the same
      patch, and I added a test for a weekly one.

    ╭────────────────────────────────────────────╮
    │ >                                          │
    ╰────────────────────────────────────────────╯
      ? for shortcuts
    """

    private static let shell = """
    ubuntu@neopoke:~/projects/neopoke$ git status -sb
    ## fix/calendar-kind-change
    ubuntu@neopoke:~/projects/neopoke$
    """

    private static var usage: [String: Any] {
        let now = Date().timeIntervalSince1970
        return [
            "claude": [
                "five_hour": ["used_percentage": 42, "resets_at": now - 600, "window_minutes": 300],
                "seven_day": ["used_percentage": 86, "resets_at": now + 260_000, "window_minutes": 10080],
                "at": ago(420),
            ],
            "codex": [
                "primary": ["used_percentage": 12, "resets_at": now + 9000, "window_minutes": 300],
                "at": ago(5 * 1440),
            ],
            "go": [
                "rolling": ["percent": 8, "resets_at": ago(-120)],
                "weekly": ["percent": 31, "resets_at": ago(-5000)],
                "monthly": ["percent": 64, "resets_at": ago(-30000)],
            ],
        ]
    }

    private static var channels: [[String: Any]] {
        [
            ["id": "!main:hanzpo.com", "name": "neo", "kind": "main", "muted": false, "busy": true,
             "last": ["role": "user", "text": "And move the dentist to next week", "ts": ago(1)]],
            ["id": "!jobs:hanzpo.com", "name": "SWE jobs", "kind": "swejobs", "muted": false, "busy": false,
             "last": ["role": "assistant", "text": "[swejobs] 3 new postings: Linear (Product Engineer), Figma (Software Engineer, New Grad), Stripe (Backend Intern)", "ts": ago(48)]],
            ["id": "!inbox:hanzpo.com", "name": "Inbox", "kind": "inbox", "muted": false, "busy": false,
             "last": ["role": "assistant", "text": "Your Air Canada receipt arrived. Nothing else needs you.", "ts": ago(1600)]],
            ["id": "!school:hanzpo.com", "name": "School", "kind": "school", "muted": true, "busy": false,
             "last": ["role": "assistant", "text": "ECON 371 problem set 4 is due Friday at 11:59 PM.", "ts": ago(4500)]],
        ]
    }

    private static var chat: [String: Any] {
        [
            "room": "!main:hanzpo.com", "busy": true,
            "turns": [
                ["id": 1, "role": "user", "text": "What's on tomorrow?", "ts": ago(64)],
                ["id": 2, "role": "assistant", "ts": ago(63),
                 "text": "Three things:\n\n**9:30 AM** ECON 371 lecture\n**1:00 PM** Dentist, Dr. Lam\n**6:00 PM** Dinner with Maya\n\nThe dentist overlaps with your `CPSC 320` office hours."],
                ["id": 3, "role": "user", "text": "How is the calendar fix going?", "ts": ago(5)],
                ["id": 4, "role": "assistant", "ts": ago(4),
                 "text": "Claude finished it and opened [pull request #212](https://hq.hanzpo.com/?task=47). Checks are passing."],
                ["id": 5, "role": "user", "text": "And move the dentist to next week", "ts": ago(1)],
            ],
        ]
    }

    private static var feed: [String: Any] {
        [
            "room": "!jobs:hanzpo.com", "busy": false,
            "turns": [
                ["id": 1, "role": "system", "ts": ago(1490),
                 "text": "[swejobs] 2 new postings:\n**Vercel** Software Engineer, Runtime\n**Ramp** Frontend Engineer"],
                ["id": 2, "role": "system", "ts": ago(48),
                 "text": "[swejobs] 3 new postings:\n**Linear** Product Engineer\n**Figma** Software Engineer, New Grad\n**Stripe** Backend Intern"],
                ["id": 3, "role": "user", "ts": ago(20), "text": "Which of these take new grads?"],
                ["id": 4, "role": "assistant", "ts": ago(19),
                 "text": "Figma's role is for new grads. Linear and Stripe ask for a year or more, though Stripe's is an internship you could still apply to."],
                ["id": 5, "role": "assistant", "ts": ago(19), "text": "Want me to draft the Figma application?"],
            ],
        ]
    }
}
#endif
