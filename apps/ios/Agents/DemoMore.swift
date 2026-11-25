#if DEBUG
import UIKit

/// The demo's jobs, browser tabs, logins and settings, after the board's demo.ts.
extension Demo {
    private static func iso(_ minutesAgo: Double) -> String {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.string(from: Date().addingTimeInterval(-minutesAgo * 60))
    }

    private static func dayISO(_ n: Int) -> String {
        isoString(Calendar.current.date(byAdding: .day, value: n, to: Date()) ?? Date())
    }

    /// Answers the routes this file knows; nil for the rest.
    static func more(_ method: String, _ parts: [String], _ req: [String: Any]) -> Any? {
        let route = parts.dropFirst().joined(separator: "/")
        switch (method, route) {
        case ("POST", "agents/login"):
            let host = req["host"] as? String ?? "ec2"
            return ["command": host == "mac" ? "claude /login" : "ssh -t neopoke claude-login"]
        case ("GET", "jobs"):
            return ["jobs": jobs, "stages": Array(moves.keys), "moves": moves]
        case ("POST", "jobs"):
            let url = req["url"] as? String ?? ""
            if let j = jobs.first(where: { $0["url"] as? String == url }) { return ["job": j, "new": false] }
            let host = URL(string: url)?.host() ?? "example.com"
            let company = host.split(separator: ".").first.map { $0.capitalized } ?? "Company"
            let id = (jobs.compactMap { $0["id"] as? Int }.max() ?? 0) + 1
            var j = job(id, company, (req["title"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "Software Engineer Intern", "", "new", 0, url)
            j["source"] = "manual"
            jobs.insert(j, at: 0)
            return ["job": j, "new": true]
        case ("GET", "jobs/profile"):
            return ["profile": profile, "accounts": [["host": "nvidia.wd5.myworkdayjobs.com", "email": "hanz@example.com", "password": "Xq7!kP2m#Rt9wLz4", "created_at": iso(0)]]]
        case ("POST", "jobs/profile"):
            var p = req
            if var files = p["files"] as? [String: [String: Any]] {
                for (k, f) in files {
                    var f = f
                    if let d = f["data"] as? String { f["size"] = d.count * 3 / 4 }
                    f["data"] = nil
                    files[k] = f
                }
                p["files"] = files
            }
            profile = p
            return ["profile": profile]
            let d = req["day"] as? String ?? dayISO(0)
            let note = req["note"] as? String ?? ""
            }
        case ("GET", "settings"):
            return settings
        case ("POST", "settings"):
            let key = req["key"] as? String ?? ""
            guard let i = settings.firstIndex(where: { $0["key"] as? String == key }) else { return ["error": "unknown setting"] }
            let value = req["value"] ?? NSNull()
            if let a = value as? [Any], a.isEmpty, settings[i]["choices"] != nil { return ["error": "\(key) needs at least one"] }
            settings[i]["value"] = value
            settings[i]["overridden"] = true
            return ["key": key, "value": value]
        case ("POST", "settings/reset"):
            let key = req["key"] as? String ?? ""
            guard let i = settings.firstIndex(where: { $0["key"] as? String == key }) else { return ["error": "unknown setting"] }
            settings[i]["value"] = settings[i]["default"] ?? ""
            settings[i]["overridden"] = false
            return ["key": key, "value": settings[i]["value"]!]
        case ("GET", "browser/tabs"):
            return tabs
        case ("POST", "browser/tabs"):
            let url = req["url"] as? String ?? ""
            let t: [String: Any] = ["id": "t\(tabs.count + 1)", "url": url.isEmpty ? "about:blank" : url, "title": url.isEmpty ? "New tab" : url, "type": "page", "holder": ["by": "hanz"], "yours": true]
            tabs.append(t)
            return t
        case ("GET", "logins"):
            return logins()
        case ("POST", "logins/code"):
            codeAt = Date()
            return ["ok": true]
        case ("GET", "projects"), ("POST", "projects/sync"):
            return demoProjects
        case ("POST", "projects"):
            let name = (req["name"] as? String ?? "new-repo").trimmingCharacters(in: .whitespacesAndNewlines)
            let p: [String: Any] = [
                "full_name": "hanzpo/\(name)", "owner": "hanzpo", "name": name,
                "description": req["description"] as? String ?? "", "homepage": "", "default_branch": "main",
                "private": req["private"] as? Bool ?? true, "archived": false, "fork": false,
                "pushed_at": iso(0), "ci_status": "", "open_prs": [[String: Any]](), "hosts": [String](),
                "pinned": true, "default_host": req["default_host"] as? String ?? "", "default_agent": "", "synced_at": iso(0),
            ]
            demoProjects.insert(p, at: 0)
            return ["project": p]
        default:
            break
        }
        if parts.count >= 4, parts[1] == "projects", method == "POST" {
            let full = "\(parts[2])/\(parts[3])"
            guard let i = demoProjects.firstIndex(where: { ($0["full_name"] as? String)?.lowercased() == full.lowercased() }) else {
                return ["error": "project not found"]
            }
            if parts.count == 4 {
                if let pinned = req["pinned"] as? Bool { demoProjects[i]["pinned"] = pinned }
                if let host = req["default_host"] as? String { demoProjects[i]["default_host"] = host }
                if let agent = req["default_agent"] as? String { demoProjects[i]["default_agent"] = agent }
                return demoProjects[i]
            }
            if parts.count == 5, parts[4] == "refresh" { return demoProjects[i] }
            if parts.count == 7, parts[4] == "prs", let num = Int(parts[5]) {
                let prs = (demoProjects[i]["open_prs"] as? [[String: Any]] ?? []).filter { $0["number"] as? Int != num }
                demoProjects[i]["open_prs"] = prs
                return ["ok": true, "project": demoProjects[i]]
            }
        }
        if parts.count == 3, parts[1] == "jobs", let id = Int(parts[2]), method == "GET" {
            return ["job": jobs.first { $0["id"] as? Int == id } ?? [:], "history": history[id] ?? []]
        }
        if parts.count >= 3, parts[1] == "jobs", let id = Int(parts[2]), method == "POST", let i = jobs.firstIndex(where: { $0["id"] as? Int == id }) {
            switch parts.count == 4 ? parts[3] : "" {
            case "stage":
                let stage = req["stage"] as? String ?? ""
                let from = jobs[i]["stage"] as? String ?? ""
                guard (moves[from] ?? []).contains(stage) else { return ["error": "can't go from \(from) to \(stage)"] }
                jobs[i]["stage"] = stage
                history[id, default: []].append(["from": from, "to": stage, "note": "", "at": iso(0)])
            case "fill":
                let from = jobs[i]["stage"] as? String ?? ""
                guard (moves[from] ?? []).contains("filling") else { return ["error": "can't go from \(from) to filling"] }
                jobs[i]["stage"] = "review"
                jobs[i]["tab"] = "t1"
                jobs[i]["fill_report"] = report
                history[id, default: []].append(["from": from, "to": "filling", "note": "", "at": iso(0)])
                history[id, default: []].append(["from": "filling", "to": "review", "note": "filled 11, 1 to check, 2 need you", "at": iso(0)])
            default:
                for (k, v) in req where ["company", "title", "location", "notes", "starred"].contains(k) { jobs[i][k] = v }
            }
            return ["job": jobs[i]]
        }
        if parts.count == 5, parts[1] == "browser", method == "POST" {
            let id = parts[3]
            guard let i = tabs.firstIndex(where: { $0["id"] as? String == id }) else { return ["ok": true] }
            if parts[4] == "close" { tabs.remove(at: i) }
            return ["ok": true]
        }
        if parts.count == 4, parts[1] == "logins", method == "POST" {
            return ["ok": true, "started": true]
        }
        return nil
    }

    // MARK: Jobs

    private static let moves: [String: [String]] = [
        "new": ["saved", "filling", "applied", "skipped"],
        "saved": ["new", "filling", "applied", "skipped"],
        "filling": ["review", "fill_failed"],
        "fill_failed": ["filling", "saved", "applied", "skipped"],
        "review": ["filling", "saved", "applied", "skipped"],
        "applied": ["assessment", "interviewing", "offer", "rejected", "withdrawn"],
        "assessment": ["interviewing", "offer", "rejected", "withdrawn"],
        "interviewing": ["offer", "rejected", "withdrawn"],
        "offer": ["accepted", "declined"],
        "skipped": ["new", "saved"],
    ]

    private static func job(_ id: Int, _ company: String, _ title: String, _ location: String, _ stage: String, _ hoursAgo: Double, _ url: String? = nil) -> [String: Any] {
        let at = iso(hoursAgo * 60)
        let u = url ?? "https://job-boards.greenhouse.io/\(company.lowercased().filter(\.isLetter))/jobs/\(id)"
        let ats = u.contains("lever") ? "lever" : u.contains("ashby") ? "ashby" : u.contains("workday") ? "workday" : "greenhouse"
        return [
            "id": id, "url": u, "company": company, "title": title, "location": location, "ats": ats, "source": "simplify",
            "posted_at": at, "found_at": at, "stage": stage, "stage_at": at, "applied_at": ["applied", "interviewing"].contains(stage) ? at : NSNull(),
            "notes": "", "starred": false, "tab": "", "fill_report": "", "fill_error": "",
        ]
    }

    private static var report: String {
        let rows: [[String: Any]] = [
            ["label": "Full name", "required": true, "status": "filled", "key": "Full name", "value": "Hanz Po", "confidence": 0.99, "reason": ""],
            ["label": "Email", "required": true, "status": "filled", "key": "Email", "value": "hanz@example.com", "confidence": 0.99, "reason": ""],
            ["label": "Resume/CV", "required": true, "status": "filled", "key": "Resume", "value": "resume.pdf", "confidence": 1, "reason": ""],
            ["label": "Expected graduation", "required": true, "status": "uncertain", "key": "Graduation date", "value": "April 2029", "confidence": 0.62, "reason": ""],
            ["label": "Why Stripe?", "required": true, "status": "skip", "key": "", "value": "", "confidence": NSNull(), "reason": "unrecognized field"],
            ["label": "Anything else we should know?", "required": true, "status": "skip", "key": "", "value": "", "confidence": NSNull(), "reason": "unrecognized field"],
        ]
        let r: [String: Any] = ["at": iso(0), "url": "https://jobs.lever.co/stripe/123/apply", "classifier": "jev", "steps": ["opened the form", "found 14 fields"],
                                "filled": 11, "check": 1, "needs": 2, "rows": rows]
        return String(data: (try? JSONSerialization.data(withJSONObject: r)) ?? Data(), encoding: .utf8) ?? ""
    }

    nonisolated(unsafe) private static var jobs: [[String: Any]] = {
        var stripe = job(12, "Stripe", "Software Engineer Intern, Summer 2027", "Toronto, ON", "review", 3, "https://jobs.lever.co/stripe/123")
        stripe["tab"] = "t1"
        stripe["fill_report"] = report
        stripe["starred"] = true
        var figma = job(8, "Figma", "Software Engineer Intern", "San Francisco, CA", "fill_failed", 30)
        figma["fill_error"] = "Workday sent a verification email; verify it, then fill again"
        return [
            stripe,
            job(11, "Jane Street", "Software Engineer Intern", "New York, NY", "new", 1),
            job(10, "Ramp", "Software Engineer Intern", "New York, NY", "new", 5, "https://jobs.ashbyhq.com/ramp/abc"),
            job(9, "Nvidia", "Performance Engineering Intern", "Santa Clara, CA", "saved", 20, "https://nvidia.wd5.myworkdayjobs.com/External/job/1"),
            figma,
            job(7, "Databricks", "Software Engineering Intern", "San Francisco, CA", "applied", 70),
            job(6, "Shopify", "Dev Degree Intern", "Toronto, ON", "interviewing", 200),
            job(5, "Meta", "Production Engineering Intern", "Menlo Park, CA", "rejected", 400),
            job(4, "Palantir", "Software Engineer Intern", "New York, NY", "skipped", 90, "https://jobs.lever.co/palantir/1"),
        ]
    }()

    nonisolated(unsafe) private static var history: [Int: [[String: Any]]] = [
        12: [
            ["from": "new", "to": "filling", "note": "", "at": iso(60)],
            ["from": "filling", "to": "review", "note": "filled 11, 1 to check, 2 need you", "at": iso(58)],
        ],
    ]

    nonisolated(unsafe) private static var profile: [String: Any] = [
        "profile": ["first_name": "Hanz", "last_name": "Po", "email": "hanz@example.com", "school": "University of Waterloo",
                    "degree": "Bachelor of Computer Science", "major": "Computer Science", "graduation_year": "2029"],
        "customAnswers": [["question": "How did you hear about us?", "answer": "LinkedIn"]],
        "workAuth": [["country": "Canada", "sponsorship": "No"]],
        "files": ["resume": ["name": "resume.pdf", "type": "application/pdf", "size": 98213]],
        "settings": [String: Any](),
    ]

    // MARK: Settings

    nonisolated(unsafe) private static var settings: [[String: Any]] = [
        ["key": "profile.name", "label": "Your name", "type": "string", "value": "Hanz", "default": "", "overridden": true, "description": "What Home greets you as"],
        ["key": "workers.max_concurrent", "label": "Workers at once", "type": "number", "value": 3, "default": 3, "min": 1, "max": 8, "overridden": false, "description": "How many background workers may run at once"],
        ["key": "durable.agents", "label": "Agents offered", "type": "string[]", "value": ["claude", "opencode"], "default": ["claude", "opencode"], "choices": ["claude", "codex", "opencode"], "overridden": false, "description": "Coding agents new durable tasks can use; the others stay installed but aren't offered"],
        ["key": "durable.agent", "label": "Default agent", "type": "string", "value": "claude", "default": "claude", "choices": ["claude", "codex", "opencode"], "overridden": false, "description": "Coding agent for durable tasks that don't name one; the first offered agent when this one is off"],
        ["key": "durable.model.claude", "label": "Claude model", "type": "string", "value": "", "default": "", "overridden": false, "description": "Model for Claude Code tasks (blank: Claude Code's default)"],
        ["key": "durable.model.codex", "label": "Codex model", "type": "string", "value": "", "default": "", "overridden": false, "description": "Model for Codex tasks, e.g. gpt-5.6-luna (blank: Codex's default)"],
        ["key": "durable.model.opencode", "label": "OpenCode model", "type": "string", "value": "", "default": "", "overridden": false, "description": "Model for OpenCode tasks as provider/model (blank: OpenCode's default)"],
        ["key": "model.chat", "label": "Chat model", "type": "string", "value": "claude-opus-5-5", "default": "claude-opus-5-5", "overridden": false, "description": "The model neo answers with"],
        ["key": "thread.idle_minutes", "label": "Conversation reset after", "type": "number", "value": 60, "default": 60, "min": 5, "max": 1440, "overridden": false, "description": "Minutes of silence before a conversation resets on its own"],
        ["key": "memory.recall_max", "label": "Facts per turn", "type": "number", "value": 5, "default": 5, "min": 0, "max": 20, "overridden": false, "description": "Max remembered facts injected per turn (0 disables recall)"],
        ["key": "brief.enabled", "label": "Morning brief", "type": "boolean", "value": true, "default": true, "overridden": false, "description": "Post the 8am brief (today's events, deadlines, mail needing action)"],
        ["key": "email.urgent_interrupt", "label": "Urgent email right away", "type": "boolean", "value": true, "default": true, "overridden": false, "description": "Post right away when an email needs action now (else it waits for the morning brief)"],
        ["key": "d2l.courses", "label": "D2L courses", "type": "string[]", "value": ["CS 240", "STAT 231"], "default": [String](), "overridden": true, "description": "D2L course name prefixes to monitor, e.g. ECON 371"],
        ["key": "swejobs.enabled", "label": "Internship alerts", "type": "boolean", "value": true, "default": true, "overridden": false, "description": "Watch company boards for new SWE/quant internships every minute"],
        ["key": "notify.room", "label": "Notification room", "type": "string", "value": "", "default": "", "overridden": false, "description": "Matrix room id where recipes post (defaults to the owner DM)"],
        ["key": "sites.logins", "label": "Site logins", "type": "string[]", "value": ["uwaterloo|uwaterloo.ca|…"], "default": [String](), "overridden": false, "description": "Sites neo can log into itself"],
    ]

    // MARK: Browser

    nonisolated(unsafe) private static var demoProjects: [[String: Any]] = [
        [
            "full_name": "hanzpo/neopoke", "owner": "hanzpo", "name": "neopoke",
            "description": "Hanz's personal assistant, neo, and HQ board", "homepage": "https://hq.hanzpo.com",
            "default_branch": "main", "private": true, "archived": false, "fork": false,
            "pushed_at": iso(12), "ci_status": "passing",
            "open_prs": [["number": 14, "title": "Usage panel on the board", "url": "https://github.com/hanzpo/neopoke/pull/14", "state": "draft", "checks": "pending", "branch": "usage-panel", "updated_at": iso(10)]],
            "hosts": ["ec2", "mac"], "pinned": true, "default_host": "ec2", "default_agent": "", "synced_at": iso(2),
        ],
        [
            "full_name": "hanzpo/spendy", "owner": "hanzpo", "name": "spendy",
            "description": "Web app over the hledger journal", "homepage": "https://spendy.hanzpo.com",
            "default_branch": "main", "private": true, "archived": false, "fork": false,
            "pushed_at": iso(240), "ci_status": "passing",
            "open_prs": [["number": 9, "title": "Auto-categorize recurring coffee shops", "url": "https://github.com/hanzpo/spendy/pull/9", "state": "open", "checks": "passing", "branch": "neo/task-61", "updated_at": iso(90)]],
            "hosts": ["ec2", "mac"], "pinned": true, "default_host": "ec2", "default_agent": "", "synced_at": iso(2),
        ],
    ]

    nonisolated(unsafe) private static var tabs: [[String: Any]] = [
        ["id": "t1", "url": "https://jobs.lever.co/stripe/123/apply", "title": "Stripe - Software Engineer Intern, Summer 2027", "type": "page", "holder": ["by": "job:12", "label": "Ready to review: Stripe"], "yours": true],
        ["id": "t2", "url": "https://learn.uwaterloo.ca/d2l/home", "title": "Homepage - University of Waterloo", "type": "page", "yours": false],
        ["id": "t3", "url": "https://mail.google.com/mail/u/0/", "title": "Inbox - Gmail", "type": "page", "holder": ["by": "hanz"], "yours": true],
    ]

    /// A stand-in screenshot of a page: its title and a form.
    static func frame(_ title: String, fields: [String], size: CGSize = CGSize(width: 1120, height: 780)) -> Data {
        let k = size.width / 1120
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let img = UIGraphicsImageRenderer(size: size, format: format).image { ctx in
            UIColor.white.setFill()
            ctx.fill(CGRect(origin: .zero, size: size))
            let m: CGFloat = k < 0.6 ? 20 : 48
            (title as NSString).draw(in: CGRect(x: m, y: 32, width: size.width - 2 * m, height: 80), withAttributes: [.font: UIFont.systemFont(ofSize: k < 0.6 ? 22 : 28, weight: .semibold), .foregroundColor: UIColor(white: 0.07, alpha: 1)])
            for (i, l) in fields.enumerated() {
                let y = CGFloat(130 + i * 84)
                (l as NSString).draw(at: CGPoint(x: m, y: y), withAttributes: [.font: UIFont.systemFont(ofSize: 15), .foregroundColor: UIColor(white: 0.33, alpha: 1)])
                UIColor(white: 0.8, alpha: 1).setStroke()
                UIBezierPath(roundedRect: CGRect(x: m, y: y + 24, width: min(520, size.width - 2 * m), height: 40), cornerRadius: 6).stroke()
            }
        }
        return img.jpegData(compressionQuality: 0.8) ?? Data()
    }

    // MARK: Logins

    nonisolated(unsafe) private static var codeAt: Date?

    private static func logins() -> [String: Any] {
        let sec = { (m: Double) in Date().timeIntervalSince1970 - m * 60 }
        let done = codeAt.map { Date().timeIntervalSince($0) > 3 } ?? false
        let learn: [String: Any] = [
            "site": "uwaterloo-learn", "hosts": ["learn.uwaterloo.ca", "outline.uwaterloo.ca"], "loginUrl": "https://learn.uwaterloo.ca/d2l/login",
            "doneOrigin": "https://learn.uwaterloo.ca", "credentialsSite": "uwaterloo", "credentials": true,
            "running": done ? NSNull() : iso(0.6), "waitingForCode": !done, "pausedUntil": NSNull(),
            "last": done ? ["started": iso(1), "finished": iso(0), "ok": true, "message": "logged into learn.uwaterloo.ca (41s)", "asked": true]
                : ["started": iso(400), "finished": iso(396), "ok": false, "message": "login to learn.uwaterloo.ca failed: timed out waiting for the Duo passcode", "asked": false],
            "session": done ? ["loggedIn": true, "at": iso(0), "how": "login"] : ["loggedIn": false, "at": iso(0.7), "how": "expired"],
        ]
        var steps: [[String: Any]] = [
            ["at": sec(0.6), "text": "Opening learn.uwaterloo.ca/d2l/login"],
            ["at": sec(0.55), "text": "On idp.uwaterloo.ca/idp/profile/SAML2/Redirect/SSO"],
            ["at": sec(0.54), "text": "Typed the username (hpo)"],
            ["at": sec(0.5), "text": "Typed the password"],
            ["at": sec(0.45), "text": "On api-1234.duosecurity.com/frame/v4/auth/prompt"],
            ["at": sec(0.42), "text": "Duo texted you a passcode"],
        ]
        if done { steps.append(["at": sec(0), "text": "Signed in, on learn.uwaterloo.ca/d2l/home"]) }
        return [
            "browser": true,
            "sites": [
                [
                    "site": "uwaterloo", "hosts": ["uwaterloo.ca"], "loginUrl": "https://uwaterloo.ca/final-examination-schedule/saml_login",
                    "doneOrigin": "https://uwaterloo.ca", "credentialsSite": "uwaterloo", "credentials": true, "running": NSNull(),
                    "waitingForCode": false, "pausedUntil": NSNull(),
                    "last": ["started": iso(185), "finished": iso(184), "ok": true, "message": "logged into uwaterloo.ca (6.1s)", "asked": false],
                    "session": ["loggedIn": true, "at": iso(42), "how": "check"],
                ],
                learn,
            ],
            "live": [
                "site": "uwaterloo-learn", "url": "https://learn.uwaterloo.ca/d2l/login", "running": !done, "phase": done ? "done" : "code",
                "started_at": sec(0.6), "finished_at": done ? sec(0) as Any : NSNull(), "ok": done ? true as Any : NSNull(), "error": NSNull(),
                "shot_at": sec(0.05), "steps": steps,
            ],
        ]
    }
}
#endif
