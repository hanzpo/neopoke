import Foundation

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

private let days = ["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"]
private let months = ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"]
private let monthNames = ["january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"]
private let dayWords = ["sun": 0, "mon": 1, "tue": 2, "tues": 2, "wed": 3, "thu": 4, "thur": 4, "thurs": 4, "fri": 5, "sat": 6]

private func addDays(_ d: Date, _ n: Int) -> Date {
    let cal = Calendar.current
    return cal.date(byAdding: .day, value: n, to: cal.startOfDay(for: d)) ?? d
}

private func weekday(_ d: Date) -> Int { Calendar.current.component(.weekday, from: d) - 1 }

/// Next Monday, for "next week".
func nextWeek(_ now: Date = Date()) -> Date {
    let n = (8 - weekday(now)) % 7
    return addDays(now, n == 0 ? 7 : n)
}

private func dayFor(_ word: String, _ now: Date) -> Date? {
    var w = word.lowercased()
    if w.hasSuffix(".") { w.removeLast() }
    if w == "today" || w == "tod" { return addDays(now, 0) }
    if w == "tomorrow" || w == "tmr" || w == "tmrw" { return addDays(now, 1) }
    let di = days.firstIndex(of: w) ?? dayWords[w] ?? -1
    if di >= 0 {
        let n = (di - weekday(now) + 7) % 7
        return addDays(now, n == 0 ? 7 : n)
    }
    return nil
}

private func monthDay(_ m: String, _ d: String, _ now: Date) -> Date? {
    let w = m.lowercased()
    let mi = months.firstIndex(of: w) ?? (w == "sept" ? 8 : monthNames.firstIndex(of: w) ?? -1)
    let day = Int(d) ?? 0
    if mi < 0 || day == 0 || day > 31 { return nil }
    let cal = Calendar.current
    let year = cal.component(.year, from: now)
    guard var out = cal.date(from: DateComponents(year: year, month: mi + 1, day: day)) else { return nil }
    if out < addDays(now, -1) { out = cal.date(from: DateComponents(year: year + 1, month: mi + 1, day: day)) ?? out }
    return out
}

private let dueRules: [(NSRegularExpression, ([String], Date) -> Date?)] = {
    func re(_ p: String, _ ci: Bool = true) -> NSRegularExpression {
        try! NSRegularExpression(pattern: p, options: ci ? [.caseInsensitive] : [])
    }
    return [
        (re(#"\s+(?:by\s+|on\s+|due\s+)?next week$"#), { _, now in nextWeek(now) }),
        (re(#"\s+in (\d{1,2}) days?$"#), { m, now in addDays(now, Int(m[1]) ?? 0) }),
        (re(#"\s+(?:by\s+|on\s+|due\s+)?([a-z]{3,9})\.? (\d{1,2})$"#), { m, now in monthDay(m[1], m[2], now) }),
        (re(#"\s+(?:by\s+|on\s+|due\s+)?(\d{1,2}) ([a-z]{3,9})\.?$"#), { m, now in monthDay(m[2], m[1], now) }),
        (re(#"\s+(?:by\s+|on\s+|due\s+)?(\d{1,2})/(\d{1,2})$"#, false), { m, now in
            let i = (Int(m[1]) ?? 0) - 1
            return monthDay(months.indices.contains(i) ? months[i] : "", m[2], now)
        }),
        (re(#"\s+(?:by\s+|on\s+|due\s+)?([a-z]+)$"#), { m, now in dayFor(m[1], now) }),
    ]
}()

/// A due date typed at the end of a to-do ("call sam tomorrow", "essay fri", "nov 20",
/// "in 3 days", "next week"): the text without it and the date, or the text as it was.
func parseDue(_ input: String, now: Date = Date()) -> (text: String, due: String?) {
    let s = input.trimmingCharacters(in: .whitespacesAndNewlines)
    let ns = s as NSString
    for (re, f) in dueRules {
        guard let m = re.firstMatch(in: s, range: NSRange(location: 0, length: ns.length)) else { continue }
        let groups = (0..<m.numberOfRanges).map { m.range(at: $0).location == NSNotFound ? "" : ns.substring(with: m.range(at: $0)) }
        if let d = f(groups, now) {
            return (ns.substring(to: m.range.location).trimmingCharacters(in: .whitespacesAndNewlines), isoString(d))
        }
    }
    return (s, nil)
}

/// "Today", "Tomorrow", "Yesterday", a weekday this week, else "Nov 12".
func shortDate(_ iso: String) -> String {
    guard let d = isoDay(iso) else { return iso }
    let cal = Calendar.current
    let n = cal.dateComponents([.day], from: cal.startOfDay(for: Date()), to: cal.startOfDay(for: d)).day ?? 0
    switch n {
    case 0: return "Today"
    case 1: return "Tomorrow"
    case -1: return "Yesterday"
    case 2..<7: return d.formatted(.dateTime.weekday(.abbreviated))
    default: return d.formatted(.dateTime.month(.abbreviated).day())
    }
}
