import SwiftUI

private let flows: [(id: String, label: String)] = [("none", "None"), ("spotting", "Spotting"), ("light", "Light"), ("medium", "Medium"), ("heavy", "Heavy")]
private let phases = ["period": "Period", "follicular": "Follicular", "fertile": "Fertile window", "luteal": "Luteal", "late": "Late"]

private func cycleDate(_ s: String) -> Date { isoDay(s) ?? Date() }
private func shortDay(_ s: String) -> String { cycleDate(s).formatted(.dateTime.month(.abbreviated).day()) }
private func span(_ a: String, _ b: String) -> Int { Calendar.current.dateComponents([.day], from: cycleDate(a), to: cycleDate(b)).day ?? 0 }
private func shift(_ s: String, _ n: Int) -> String { isoString(Calendar.current.date(byAdding: .day, value: n, to: cycleDate(s)) ?? Date()) }
private func inDays(_ n: Int) -> String { n == 0 ? "Today" : n == 1 ? "Tomorrow" : n > 0 ? "In \(n) days" : "\(-n) days ago" }

/// A period tracker: log days, see the cycle and what's coming.
struct CycleView: View {
    @Environment(AppModel.self) private var model
    @State private var data: CycleSummary?
    @State private var error: String?
    @State private var name = ""
    @State private var month: Date = {
        let start = Calendar.current.dateInterval(of: .month, for: Date())?.start ?? Date()
        #if DEBUG
        // Simulator testing: `-cycleBack 1` opens on last month.
        let n = -UserDefaults.standard.integer(forKey: "cycleBack")
        return Calendar.current.date(byAdding: .month, value: n, to: start) ?? start
        #else
        return start
        #endif
    }()
    @State private var editing: String? = {
        #if DEBUG
        // Simulator testing: `-sheet cycleDay` opens today's log.
        return UserDefaults.standard.string(forKey: "sheet") == "cycleDay" ? todayISO() : nil
        #else
        return nil
        #endif
    }()

    var body: some View {
        VStack(spacing: 0) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text("Cycle").font(.inter(24, .semibold)).tracking(-0.4).foregroundStyle(Color.text1).accessibilityAddTraits(.isHeader)
                if !name.isEmpty { Text(name).font(.inter(17)).foregroundStyle(Color.text3) }
                Spacer(minLength: 0)
                RoundButton(icon: "plus", label: "Log today") { editing = data?.today ?? todayISO() }
                    .alignmentGuide(.firstTextBaseline) { $0[VerticalAlignment.center] + 6 }
            }
            .frame(height: 44)
            .padding(.horizontal, 20)
            .padding(.top, 2)
            .padding(.bottom, 10)
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if let error { Text(error).font(.inter(14)).foregroundStyle(Color.tRed).padding(.bottom, 12) }
                    if let data {
                        stats(data)
                        calendar(data).padding(.top, 24)
                        history(data).padding(.top, 28)
                    }
                }
                .padding(.horizontal, 20)
                .padding(.bottom, 110)
            }
            .refreshable { await load() }
        }
        .background(Color.bg)
        .task { await load() }
        .task {
            guard let api = model.api, let s = try? await api.settings() else { return }
            name = s.first { $0.key == "cycle.name" }?.value.string ?? ""
        }
        .sheet(item: Binding(get: { editing.map(DayRef.init) }, set: { editing = $0?.id })) { ref in
            if let data {
                DayEditor(day: data.days.first { $0.day == ref.id } ?? CycleDay(day: ref.id, flow: "none", symptoms: [], note: ""),
                          choices: data.symptomChoices, save: save)
            }
        }
    }

    private struct DayRef: Identifiable { let id: String }

    private func load() async {
        guard let api = model.api else { return }
        do {
            data = try await api.cycle()
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func save(_ d: CycleDay) {
        data?.days.removeAll { $0.day == d.day }
        data?.days.append(d)
        Task {
            do {
                guard let api = model.api else { return }
                data = try await api.logCycle(d)
            } catch {
                self.error = error.localizedDescription
                await load()
            }
        }
    }

    private func stats(_ d: CycleSummary) -> some View {
        let next = d.next.first
        return Grid(horizontalSpacing: 10, verticalSpacing: 10) {
            GridRow {
                stat("Cycle day", d.cycleDay > 0 ? "Day \(d.cycleDay)" : "–", d.cycleDay > 0 ? phases[d.phase] : "Nothing logged yet")
                stat(d.late > 0 ? "Period late" : "Next period",
                     next.map { _ in d.late > 0 ? "\(d.late) day\(d.late == 1 ? "" : "s")" : shortDay(next!.periodStart) } ?? "–",
                     next.flatMap { d.late > 0 ? nil : inDays(span(d.today, $0.periodStart)) })
            }
            GridRow {
                stat("Fertile window", next.map { "\(shortDay($0.fertileStart)) – \(shortDay($0.fertileEnd))" } ?? "–", next.map { "Ovulation \(shortDay($0.ovulation))" })
                stat("Average cycle", "\(d.avgCycle) days", d.estimated ? "From settings until two cycles are logged" : "Period \(d.avgPeriod) days · varies \(d.spread) days")
            }
        }
    }

    private func stat(_ label: String, _ value: String, _ sub: String?) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(label).font(.inter(13)).foregroundStyle(Color.text3)
            Text(value).font(.inter(18, .semibold)).foregroundStyle(Color.text1).lineLimit(1).minimumScaleFactor(0.8)
            Text(sub ?? " ").font(.inter(13)).foregroundStyle(Color.text4).lineLimit(2).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .padding(12)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func calendar(_ d: CycleSummary) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 4) {
                Text(month.formatted(.dateTime.month(.wide).year())).font(.inter(16, .medium)).foregroundStyle(Color.text1)
                Spacer(minLength: 0)
                if !Calendar.current.isDate(month, equalTo: Date(), toGranularity: .month) {
                    Button("Today") { month = Calendar.current.dateInterval(of: .month, for: Date())?.start ?? Date() }
                        .buttonStyle(.plain).font(.inter(14, .medium)).foregroundStyle(Color.text3).padding(.horizontal, 8)
                }
                HeadAction(icon: "chevron.left", label: "Earlier") { page(-1) }
                HeadAction(icon: "chevron.right", label: "Later") { page(1) }
            }
            MonthGrid(month: month, data: d) { editing = $0 }
                .gesture(DragGesture(minimumDistance: 30).onEnded { v in
                    if abs(v.translation.width) > abs(v.translation.height) { page(v.translation.width < 0 ? 1 : -1) }
                })
            HStack(spacing: 14) {
                legend("Period") { Circle().fill(Color.tRed) }
                legend("Predicted") { Circle().strokeBorder(Color.tRed, style: StrokeStyle(lineWidth: 1.5, dash: [2.5, 2])) }
                legend("Fertile") { Circle().fill(Color.tTeal.opacity(0.25)) }
                legend("Ovulation") { Circle().strokeBorder(Color.tTeal, lineWidth: 1.5) }
            }
            .padding(.top, 4)
        }
    }

    private func page(_ n: Int) {
        month = Calendar.current.date(byAdding: .month, value: n, to: month) ?? month
    }

    private func legend<S: View>(_ text: String, @ViewBuilder _ swatch: () -> S) -> some View {
        HStack(spacing: 5) {
            swatch().frame(width: 10, height: 10)
            Text(text).font(.inter(12)).foregroundStyle(Color.text3)
        }
    }

    private func history(_ d: CycleSummary) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            SectionHead(title: "History", count: d.periods.count)
            if d.periods.isEmpty {
                Text("Log the days of a period and they show up here").font(.inter(15)).foregroundStyle(Color.text3).padding(.vertical, 8)
            }
            ForEach(d.periods.reversed(), id: \.start) { p in
                HStack(spacing: 12) {
                    Text(shortDay(p.start) + (p.end == p.start ? "" : " – \(shortDay(p.end))")).font(.inter(16)).foregroundStyle(Color.text1)
                    Spacer(minLength: 0)
                    Text("\(p.days) day\(p.days == 1 ? "" : "s")").font(.inter(15)).monospacedDigit().foregroundStyle(Color.text3)
                    Text(p.length > 0 ? "\(p.length)-day cycle" : "Current").font(.inter(15)).monospacedDigit().foregroundStyle(Color.text4)
                        .frame(width: 104, alignment: .trailing)
                }
                .frame(height: 44)
                Divider().overlay(Color.line)
            }
        }
    }
}

/// One month, Monday first, with the tracker's markings on each day.
private struct MonthGrid: View {
    let month: Date
    let data: CycleSummary
    let pick: (String) -> Void

    private var cells: [String?] {
        let cal = Calendar.current
        let lead = (cal.component(.weekday, from: month) + 5) % 7
        let count = cal.range(of: .day, in: .month, for: month)?.count ?? 30
        return Array(repeating: nil, count: lead) + (0..<count).map { isoString(cal.date(byAdding: .day, value: $0, to: month)!) }
    }

    var body: some View {
        let cols = Array(repeating: GridItem(.flexible(), spacing: 2), count: 7)
        let logged = Dictionary(data.days.map { ($0.day, $0) }, uniquingKeysWith: { _, b in b })
        LazyVGrid(columns: cols, spacing: 2) {
            ForEach(Array(["M", "T", "W", "T", "F", "S", "S"].enumerated()), id: \.offset) { _, d in
                Text(d).font(.inter(11)).foregroundStyle(Color.text4).frame(height: 22)
            }
            ForEach(Array(cells.enumerated()), id: \.offset) { _, d in
                if let d { DayCell(day: d, data: data, logged: logged[d]) { pick(d) } } else { Color.clear.frame(height: 46) }
            }
        }
    }
}

private struct DayCell: View {
    let day: String
    let data: CycleSummary
    let logged: CycleDay?
    let tap: () -> Void

    var body: some View {
        let today = data.today
        let flow = logged?.flow ?? "none"
        let bleed = ["light", "medium", "heavy"].contains(flow)
        let latest = data.periods.last
        let predicted = !bleed && day > today && data.next.contains { day >= $0.periodStart && day <= $0.periodEnd }
        let ongoing = !bleed && latest.map { day > $0.end && day <= today && day <= shift($0.start, data.avgPeriod - 1) && span($0.end, day) <= 1 } ?? false
        let fertile = data.next.contains { day >= $0.fertileStart && day <= $0.fertileEnd }
        let ovulation = data.next.contains { $0.ovulation == day }
        let fill: Color = switch flow {
        case "light": .tRed.opacity(0.35)
        case "medium": .tRed.opacity(0.65)
        case "heavy": .tRed
        default: .clear
        }
        Button(action: tap) {
            ZStack {
                if fertile { RoundedRectangle(cornerRadius: 8, style: .continuous).fill(Color.tTeal.opacity(0.08)) }
                Circle().fill(fill).frame(width: 32, height: 32)
                if flow == "spotting" { Circle().strokeBorder(Color.tRed.opacity(0.5), lineWidth: 1.5).frame(width: 32, height: 32) }
                if predicted || ongoing { Circle().strokeBorder(Color.tRed.opacity(0.7), style: StrokeStyle(lineWidth: 1.5, dash: [3, 2.5])).frame(width: 32, height: 32) }
                if ovulation { Circle().strokeBorder(Color.tTeal, lineWidth: 1.5).frame(width: 32, height: 32) }
                Text("\(Calendar.current.component(.day, from: cycleDate(day)))")
                    .font(.inter(15, day == today ? .semibold : .regular)).monospacedDigit()
                    .underline(day == today)
                    .foregroundStyle(flow == "medium" || flow == "heavy" ? Color.white : bleed || day == today ? Color.text1 : day > today ? Color.text3 : Color.text2)
                if !(logged?.symptoms.isEmpty ?? true) || !(logged?.note.isEmpty ?? true) {
                    Circle().fill(Color.text3).frame(width: 4, height: 4).offset(y: 19)
                }
            }
            .frame(height: 46)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(cycleDate(day).formatted(date: .complete, time: .omitted))
    }
}

/// Logs one day; every change saves.
private struct DayEditor: View {
    @State var day: CycleDay
    let choices: [String]
    let save: (CycleDay) -> Void
    @State private var note = ""
    @FocusState private var noting: Bool
    @Environment(\.dismiss) private var dismiss

    init(day: CycleDay, choices: [String], save: @escaping (CycleDay) -> Void) {
        _day = State(initialValue: day)
        _note = State(initialValue: day.note)
        self.choices = choices
        self.save = save
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            SheetHeader(title: cycleDate(day.day).formatted(.dateTime.weekday(.wide).month(.wide).day()), close: { dismiss() }) { EmptyView() }
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    SectionLabel("Flow").padding(.bottom, 8)
                    FilterPills(items: flows.map(\.label), selection: Binding(
                        get: { flows.first { $0.id == day.flow }?.label ?? "None" },
                        set: { v in set { $0.flow = flows.first { $0.label == v }?.id ?? "none" } }
                    ), compact: true)
                    SectionLabel("Symptoms").padding(.top, 20).padding(.bottom, 8)
                    FlowLayout(spacing: 6) {
                        ForEach(choices + day.symptoms.filter { !choices.contains($0) }, id: \.self) { s in
                            let on = day.symptoms.contains(s)
                            Button {
                                set { d in if on { d.symptoms.removeAll { $0 == s } } else { d.symptoms.append(s) } }
                            } label: {
                                HStack(spacing: 4) {
                                    if on { Image(systemName: "checkmark").font(.system(size: 10, weight: .bold)) }
                                    Text(s.prefix(1).uppercased() + s.dropFirst()).font(.inter(14, .medium))
                                }
                                .foregroundStyle(on ? Color.text1 : Color.text3)
                                .padding(.horizontal, 11)
                                .frame(height: 32)
                                .background(on ? Color.active : Color.clear, in: Capsule())
                                .overlay(Capsule().strokeBorder(on ? Color.line3 : Color.line2))
                                .contentShape(Capsule())
                            }
                            .buttonStyle(.plain)
                            .accessibilityAddTraits(on ? .isSelected : [])
                        }
                    }
                    SectionLabel("Note").padding(.top, 20).padding(.bottom, 8)
                    CommitField(value: day.note, prompt: "Note", multiline: true) { v in set { $0.note = v } }
                }
                .padding(.horizontal, 20)
                .padding(.bottom, 24)
            }
        }
        .background(Color.bg1)
        .presentationBackground(Color.bg1)
        .presentationDragIndicator(.hidden)
        .presentationDetents([.medium, .large])
        .sensoryFeedback(.selection, trigger: day.symptoms)
    }

    private func set(_ change: (inout CycleDay) -> Void) {
        change(&day)
        save(day)
    }
}
