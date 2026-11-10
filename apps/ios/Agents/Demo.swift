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

    static func response(_ method: String, _ path: String) -> Data {
        let route = path.split(separator: "?").first.map(String.init) ?? path
        let parts = route.split(separator: "/").map(String.init)
        let body: Any
        if method == "POST" {
            switch parts.last {
            case "message", "shell", "keys", "dev", "stop", "close": body = ["message": "Sent."]
            case "hide-finished": body = ["hidden": 0]
            case "tasks": body = tasks[0]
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
                "id": 50, "kind": "durable", "status": "queued", "hidden": 0, "host": "cloud", "agent": "claude", "agent_name": "Claude",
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
                "five_hour": ["used_percentage": 42, "resets_at": now + 7200, "window_minutes": 300],
                "seven_day": ["used_percentage": 86, "resets_at": now + 260_000, "window_minutes": 10080],
                "at": ago(1),
            ],
            "codex": [
                "primary": ["used_percentage": 12, "resets_at": now + 9000, "window_minutes": 300],
                "at": ago(4),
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
                 "text": "Claude finished it and opened [pull request #212](https://agents.hanzpo.com/?task=47). Checks are passing."],
                ["id": 5, "role": "user", "text": "And move the dentist to next week", "ts": ago(1)],
            ],
        ]
    }

    private static var feed: [String: Any] {
        [
            "room": "!jobs:hanzpo.com", "busy": false,
            "turns": [
                ["id": 1, "role": "assistant", "ts": ago(1490),
                 "text": "[swejobs] 2 new postings:\n**Vercel** Software Engineer, Runtime\n**Ramp** Frontend Engineer"],
                ["id": 2, "role": "assistant", "ts": ago(48),
                 "text": "[swejobs] 3 new postings:\n**Linear** Product Engineer\n**Figma** Software Engineer, New Grad\n**Stripe** Backend Intern"],
            ],
        ]
    }
}
#endif
