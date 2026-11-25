import SwiftUI
import UIKit

extension Color {
    init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }

    /// A token with a dark and a light value, the web's `:root` and `:root[data-theme="light"]`.
    init(dark: UIColor, light: UIColor) {
        self.init(uiColor: UIColor { $0.userInterfaceStyle == .light ? light : dark })
    }

    init(dark: UInt32, light: UInt32) {
        self.init(dark: UIColor(hex: dark), light: UIColor(hex: light))
    }

    /// Warm parchment on dark, warm sepia ink on light, at `alpha`.
    static func ink(_ alpha: CGFloat) -> Color {
        Color(
            dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: alpha),
            light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: alpha)
        )
    }

    static let bg = Color(dark: 0x100F0D, light: 0xEBE2CF)
    static let bg1 = Color(dark: 0x161412, light: 0xF3EAD8)
    static let bg2 = Color(dark: 0x1C1916, light: 0xE8DEC9)
    static let bg3 = Color(dark: 0x221F1B, light: 0xFBF6EB)
    static let pop = Color(dark: 0x24201C, light: 0xFBF6EB)
    static let termBg = Color(dark: 0x0E0D0B, light: 0xF6EFE0)
    static let hover = Color(
        dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: 0.04),
        light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: 0.045)
    )
    static let active = Color(
        dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: 0.075),
        light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: 0.08)
    )

    static let line = Color(
        dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: 0.055),
        light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: 0.08)
    )
    static let line2 = Color(
        dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: 0.09),
        light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: 0.12)
    )
    static let line3 = Color(
        dark: UIColor(red: 235 / 255, green: 224 / 255, blue: 206 / 255, alpha: 0.14),
        light: UIColor(red: 54 / 255, green: 47 / 255, blue: 40 / 255, alpha: 0.18)
    )

    static let text1 = Color(dark: 0xF2ECE1, light: 0x2E2822)
    static let text2 = Color(dark: 0xCFC5B6, light: 0x4A4138)
    static let text3 = Color(dark: 0x93897B, light: 0x736657)
    static let text4 = Color(dark: 0x665E53, light: 0x948675)

    static let tRed = Color(dark: 0xD96657, light: 0xB53A2E)
    static let tOrange = Color(dark: 0xDF8A4D, light: 0xC26A26)
    static let tYellow = Color(dark: 0xE0B758, light: 0xA4701C)
    static let tGreen = Color(dark: 0x7EA868, light: 0x4D6E3C)
    static let tBlue = Color(dark: 0x6FA3AD, light: 0x3A6B73)
    static let tTeal = Color(dark: 0x66A69C, light: 0x3C7A74)
    static let tIndigo = Color(dark: 0xD49A5A, light: 0x9E4D2A)
    static let accent = Color(dark: 0xD49A5A, light: 0x9E4D2A)
    static let link = Color(dark: 0xE0AD72, light: 0x8F4626)
    /// The filled primary button: warm ivory on dark, deep sepia ink on light.
    static let sendFill = Color(dark: 0xE6DFD2, light: 0x2E2822)
    static let onSend = Color(dark: 0x100F0D, light: 0xF6EFE0)
    /// Neutral swipe action tint with legible contrast behind white text/icons in both light and dark modes.
    static let swipeNeutral = Color.text3
}

extension UIColor {
    convenience init(hex: UInt32) {
        self.init(red: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255, blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
    }
}

enum InterWeight: CGFloat {
    case regular = 400
    case medium = 510
    case semibold = 590
}

private var interFonts: [String: UIFont] = [:]

extension UIFont {
    static func inter(_ size: CGFloat, _ weight: InterWeight = .regular) -> UIFont {
        let key = "\(size)-\(weight.rawValue)"
        if let f = interFonts[key] { return f }
        let variation = UIFontDescriptor.AttributeName(rawValue: kCTFontVariationAttribute as String)
        let tag = UIFontDescriptor.FeatureKey(rawValue: kCTFontOpenTypeFeatureTag as String)
        let value = UIFontDescriptor.FeatureKey(rawValue: kCTFontOpenTypeFeatureValue as String)
        // Variation axes by their four-character tags: 'wght' and 'opsz'.
        let d = UIFontDescriptor(fontAttributes: [
            .name: "InterVariable",
            variation: [0x7767_6874: weight.rawValue, 0x6F70_737A: min(max(size, 14), 32)],
            .featureSettings: [[tag: "cv01", value: 1], [tag: "ss03", value: 1]],
        ])
        let f = UIFont(descriptor: d, size: size)
        interFonts[key] = f
        return f
    }
}

extension Font {
    static func inter(_ size: CGFloat, _ weight: InterWeight = .regular) -> Font {
        Font(UIFont.inter(size, weight))
    }

    static func mono(_ size: CGFloat) -> Font {
        .system(size: size, design: .monospaced)
    }
}

extension Status {
    var color: Color {
        switch self {
        case .backlog: .text4
        case .queued: .text3
        case .running: .tYellow
        case .blocked: .tOrange
        case .awaiting: .tGreen
        case .done: .tIndigo
        case .failed: .tRed
        case .stopped: .text3
        }
    }
}

/// The board's StatusIcon, drawn from the same 14-unit geometry.
struct StatusIcon: View {
    let status: Status
    var size: CGFloat = 14

    var body: some View {
        Canvas { ctx, sz in
            let s = sz.width / 14
            func p(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: x * s, y: y * s) }
            let c = GraphicsContext.Shading.color(status.color)
            let glyph = GraphicsContext.Shading.color(.bg1)
            let ring = Path(ellipseIn: CGRect(x: s, y: s, width: 12 * s, height: 12 * s))
            let disc = Path(ellipseIn: CGRect(origin: .zero, size: sz))
            switch status {
            case .backlog:
                let inner = Path(ellipseIn: CGRect(x: 1.5 * s, y: 1.5 * s, width: 11 * s, height: 11 * s))
                ctx.stroke(inner, with: c, style: StrokeStyle(lineWidth: 1.4 * s, lineCap: .round, dash: [0.8 * s, 2.4 * s]))
            case .queued:
                ctx.stroke(ring, with: c, style: StrokeStyle(lineWidth: 1.5 * s, dash: [1.4 * s, 1.74 * s], dashPhase: 0.65 * s))
            case .running, .awaiting:
                ctx.stroke(ring, with: c, lineWidth: 1.5 * s)
                var pie = Path()
                pie.move(to: p(7, 7))
                pie.addLine(to: p(7, 3.5))
                pie.addArc(center: p(7, 7), radius: 3.5 * s, startAngle: .degrees(-90), endAngle: .degrees(status == .running ? 90 : 180), clockwise: false)
                pie.closeSubpath()
                ctx.fill(pie, with: c)
            case .blocked:
                ctx.fill(disc, with: c)
                var bar = Path()
                bar.move(to: p(7, 3.6))
                bar.addLine(to: p(7, 7.5))
                ctx.stroke(bar, with: glyph, style: StrokeStyle(lineWidth: 1.6 * s, lineCap: .round))
                ctx.fill(Path(ellipseIn: CGRect(x: 6.05 * s, y: 9.15 * s, width: 1.9 * s, height: 1.9 * s)), with: glyph)
            case .done:
                ctx.drawLayer { l in
                    l.fill(disc, with: c)
                    l.blendMode = .destinationOut
                    var check = Path()
                    check.move(to: p(3.5, 7.5))
                    check.addLine(to: p(5.5, 9.5))
                    check.addLine(to: p(10.5, 4.5))
                    l.stroke(check, with: .color(.black), style: StrokeStyle(lineWidth: 1.7 * s, lineCap: .round, lineJoin: .round))
                }
            case .failed, .stopped:
                ctx.fill(disc, with: c)
                var cross = Path()
                cross.move(to: p(4.7, 4.7))
                cross.addLine(to: p(9.3, 9.3))
                cross.move(to: p(9.3, 4.7))
                cross.addLine(to: p(4.7, 9.3))
                ctx.stroke(cross, with: glyph, style: StrokeStyle(lineWidth: 1.5 * s, lineCap: .round))
            }
        }
        .frame(width: size, height: size)
        .accessibilityLabel(status.word)
    }
}

struct Pill<Leading: View>: View {
    let text: String
    var mono = false
    var tint: Color = .text3
    @ViewBuilder var leading: Leading

    var body: some View {
        HStack(spacing: 4) {
            leading
            Text(text).font(mono ? .mono(11) : .inter(12, .medium)).lineLimit(1)
        }
        .foregroundStyle(tint)
        .padding(.leading, 7)
        .padding(.trailing, 8)
        .frame(height: 24)
        .overlay(Capsule().strokeBorder(Color.line2))
    }
}

extension Pill where Leading == EmptyView {
    init(_ text: String, mono: Bool = false) {
        self.init(text: text, mono: mono) { EmptyView() }
    }
}

extension Pill where Leading == PillIcon {
    init(_ text: String, icon: String) {
        self.init(text: text) { PillIcon(name: icon) }
    }
}

struct PillDot: View {
    let color: Color
    var body: some View {
        Circle().fill(color).frame(width: 7, height: 7).padding(.horizontal, 2)
    }

    static func color(for name: String) -> Color {
        let all: [Color] = [.tRed, .tOrange, .tYellow, .tGreen, .tBlue, .tIndigo, .accent]
        let n = name.unicodeScalars.reduce(UInt32(7)) { ($0 &* 31) &+ $1.value }
        return all[Int(n % UInt32(all.count))]
    }
}

struct PillIcon: View {
    let name: String
    var body: some View {
        Image(systemName: name).font(.system(size: 10, weight: .medium))
    }
}

extension PullRequest {
    var color: Color {
        switch state {
        case "open": .tGreen
        case "merged": .accent
        case "closed": .tRed
        default: .text3
        }
    }
}

struct PRIcon: View {
    let pr: PullRequest
    var body: some View {
        Image(systemName: pr.merged ? "arrow.triangle.merge" : "arrow.triangle.pull").foregroundStyle(pr.color)
    }
}

struct ChecksIcon: View {
    let pr: PullRequest
    var body: some View {
        switch pr.liveChecks {
        case "passing": Image(systemName: "checkmark").foregroundStyle(Color.tGreen)
        case "failing": Image(systemName: "xmark").foregroundStyle(Color.tRed)
        case "pending": Image(systemName: "clock").foregroundStyle(Color.tYellow)
        default: EmptyView()
        }
    }
}

struct PRPill: View {
    let pr: PullRequest
    var body: some View {
        HStack(spacing: 4) {
            PRIcon(pr: pr)
            Text("#\(pr.number)").font(.inter(12, .medium)).foregroundStyle(Color.text3)
            ChecksIcon(pr: pr)
        }
        .font(.system(size: 10, weight: .semibold))
        .padding(.leading, 7)
        .padding(.trailing, 8)
        .frame(height: 24)
        .overlay(Capsule().strokeBorder(Color.line2))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("Pull request \(pr.number), \(pr.words)")
    }
}

func markdown(_ s: String, size: CGFloat = 16) -> AttributedString {
    guard var out = try? AttributedString(markdown: s, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)) else {
        return AttributedString(s)
    }
    let styled = out.runs.compactMap { run in run.inlinePresentationIntent.map { ($0, run.range) } }
    for (intent, range) in styled {
        if intent.contains(.code) {
            out[range].font = .mono(size - 2)
            out[range].foregroundColor = .text1
        } else if intent.contains(.stronglyEmphasized) {
            out[range].font = .inter(size, .semibold)
            out[range].foregroundColor = .text1
        }
    }
    return out
}

struct HeaderIcon: View {
    let name: String
    var size: CGFloat = 44

    var body: some View {
        Image(systemName: name)
            .font(.system(size: size * 0.4, weight: .medium))
            .foregroundStyle(Color.text1)
            .frame(width: size, height: size)
            .contentShape(Rectangle())
    }
}

/// One round button, or several joined in a pill, as at the top of every Linear screen.
struct HeaderButtons<Content: View>: View {
    var size: CGFloat = 44
    @ViewBuilder var content: Content

    var body: some View {
        HStack(spacing: 0) { content }
            .frame(minWidth: size, minHeight: size)
            .background(Color.pop, in: Capsule())
            .overlay(Capsule().strokeBorder(Color.line2))
            .buttonStyle(.plain)
    }
}

struct RoundButton: View {
    let icon: String
    let label: String
    var size: CGFloat = 44
    let action: () -> Void

    var body: some View {
        HeaderButtons(size: size) {
            Button(action: action) { HeaderIcon(name: icon, size: size) }
                .accessibilityLabel(label)
        }
    }
}

struct ScreenHeader<Trailing: View>: View {
    let title: String
    @ViewBuilder var trailing: Trailing

    var body: some View {
        HStack(spacing: 12) {
            Text(title).font(.inter(24, .semibold)).tracking(-0.4).foregroundStyle(Color.text1)
                .accessibilityAddTraits(.isHeader)
            Spacer(minLength: 0)
            trailing
        }
        .frame(height: 44)
        .padding(.horizontal, 20)
        .padding(.top, 2)
        .padding(.bottom, 10)
    }
}

/// The top of a pushed page: a round back button, an optional title, and round actions.
struct PageHeader<Trailing: View>: View {
    var title: String?
    @ViewBuilder var trailing: Trailing
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        HStack(spacing: 12) {
            RoundButton(icon: "chevron.left", label: "Back") { dismiss() }
            if let title {
                Text(title).font(.inter(16, .medium)).foregroundStyle(Color.text1).lineLimit(1)
            }
            Spacer(minLength: 0)
            trailing
        }
        .frame(height: 44)
        .padding(.horizontal, 20)
        .padding(.top, 2)
        .padding(.bottom, 8)
    }
}

struct FilterPills: View {
    let items: [String]
    @Binding var selection: String
    var compact = false
    var counts: [String: Int] = [:]

    var body: some View {
        HStack(spacing: compact ? 4 : 6) {
            ForEach(items, id: \.self) { item in
                let on = item == selection
                Button { selection = item } label: {
                    HStack(spacing: 6) {
                        Text(item).foregroundStyle(on ? Color.text1 : Color.text3)
                        if let n = counts[item] { Text("\(n)").foregroundStyle(Color.text4).monospacedDigit() }
                    }
                        .font(.inter(compact ? 13 : 15, .medium))
                        .padding(.horizontal, compact ? 10 : 13)
                        .frame(height: compact ? 28 : 34)
                        .background(on ? Color.active : Color.clear, in: Capsule())
                        .overlay(Capsule().strokeBorder(on ? Color.line2 : Color.clear))
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(on ? .isSelected : [])
            }
        }
        .sensoryFeedback(.selection, trigger: selection)
    }
}

struct GroupHead<Trailing: View>: View {
    let status: Status
    let title: String
    let count: Int
    @ViewBuilder var trailing: Trailing

    var body: some View {
        HStack(spacing: 8) {
            StatusIcon(status: status, size: 14)
            Text(title).font(.inter(14, .medium)).foregroundStyle(Color.text1)
            Text("\(count)").font(.inter(14)).foregroundStyle(Color.text4).monospacedDigit()
            Spacer(minLength: 0)
            trailing
        }
        .frame(height: 32)
    }
}

/// A list section's head: an optional glyph, the title, a count, and actions on the right.
struct SectionHead<Leading: View, Trailing: View>: View {
    let title: String
    var count: Int?
    @ViewBuilder var leading: Leading
    @ViewBuilder var trailing: Trailing

    var body: some View {
        HStack(spacing: 8) {
            leading
            Text(title).font(.inter(14, .medium)).foregroundStyle(Color.text1).lineLimit(1)
            if let count { Text("\(count)").font(.inter(14)).foregroundStyle(Color.text4).monospacedDigit() }
            Spacer(minLength: 0)
            trailing
        }
        .frame(height: 32)
    }
}

extension SectionHead where Leading == EmptyView {
    init(title: String, count: Int? = nil, @ViewBuilder trailing: () -> Trailing) {
        self.init(title: title, count: count, leading: { EmptyView() }, trailing: trailing)
    }
}

extension SectionHead where Leading == EmptyView, Trailing == EmptyView {
    init(title: String, count: Int? = nil) {
        self.init(title: title, count: count, leading: { EmptyView() }, trailing: { EmptyView() })
    }
}

/// A small round action at the end of a section head.
struct HeadAction: View {
    let icon: String
    let label: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Image(systemName: icon).font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                .frame(width: 32, height: 32)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }
}

struct SectionLabel: View {
    let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.inter(14, .medium)).foregroundStyle(Color.text3)
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// The top of a Linear sheet: a round close button, a centred pill, and an action on the right.
struct SheetHeader<Trailing: View>: View {
    let title: String
    var mark = false
    let close: () -> Void
    @ViewBuilder var trailing: Trailing

    var body: some View {
        HStack(spacing: 8) {
            RoundButton(icon: "xmark", label: "Close", size: 40, action: close)
            Spacer(minLength: 0)
            HStack(spacing: 7) {
                if mark {
                    Image("Mark").resizable().frame(width: 16, height: 16).clipShape(.rect(cornerRadius: 4))
                }
                Text(title).font(.inter(15, .medium)).foregroundStyle(Color.text1).lineLimit(1).truncationMode(.tail)
            }
            .padding(.horizontal, 14)
            .frame(height: 40)
            .background(Color.pop, in: Capsule())
            .overlay(Capsule().strokeBorder(Color.line2))
            .layoutPriority(0)
            Spacer(minLength: 0)
            if Trailing.self == EmptyView.self {
                Color.clear.frame(width: 40, height: 40)
            } else {
                trailing.layoutPriority(1)
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, 16)
        .padding(.bottom, 12)
    }
}

extension View {
    func plainRow(top: CGFloat = 0, bottom: CGFloat = 0, horizontal: CGFloat = 16) -> some View {
        listRowInsets(EdgeInsets(top: top, leading: horizontal, bottom: bottom, trailing: horizontal))
            .listRowSeparator(.hidden)
            .listRowBackground(Color.bg)
    }

    func plainList() -> some View {
        listStyle(.plain)
            .scrollContentBackground(.hidden)
            .environment(\.defaultMinListRowHeight, 0)
            .contentMargins(.bottom, 96, for: .scrollContent)
            .background(Color.bg)
    }

    /// Shows `text` in the app's toast, then clears it.
    func toast(_ text: Binding<String?>) -> some View {
        modifier(ForwardToast(text: text))
    }
}

struct ForwardToast: ViewModifier {
    @Binding var text: String?
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content.onChange(of: text) {
            guard let t = text else { return }
            model.show(t)
            text = nil
        }
    }
}

/// A command to copy, in mono, copied on tap.
struct CopyCommand: View {
    let command: String
    @State private var copied = false

    var body: some View {
        Button {
            UIPasteboard.general.string = command
            copied = true
        } label: {
            HStack(alignment: .top, spacing: 10) {
                Text(command).font(.mono(12)).foregroundStyle(Color.text1).multilineTextAlignment(.leading).fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                Image(systemName: copied ? "checkmark" : "doc.on.doc").font(.system(size: 13, weight: .medium))
                    .foregroundStyle(copied ? Color.tGreen : Color.text3)
                    .contentTransition(.symbolEffect(.replace))
            }
            .padding(12)
            .background(Color.bg2, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color.line2))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(copied ? "Copied" : "Copy command")
        .sensoryFeedback(.success, trigger: copied) { _, new in new }
    }
}

/// A plain Linear button: filled for the main action, outlined for the rest.
struct LinearButton: View {
    let title: String
    var icon: String?
    var primary = false
    var busy = false
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 7) {
                if let icon { Image(systemName: icon).font(.system(size: 13, weight: .semibold)) }
                Text(title).font(.inter(15, .medium)).lineLimit(1)
            }
            .foregroundStyle(primary ? Color.onSend : Color.text1)
            .padding(.horizontal, 14)
            .frame(height: 40)
            .background(primary ? Color.sendFill : Color.pop, in: Capsule())
            .overlay(Capsule().strokeBorder(primary ? Color.clear : Color.line2))
            .opacity(busy ? 0.5 : 1)
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .disabled(busy)
    }
}

// Scoped edge-swipe back enabler for NavigationStacks whose navigation bar is hidden.
// Checks transitionCoordinator == nil so mid-transition gestures never freeze navigation.
private struct InteractivePopEnabler: UIViewControllerRepresentable {
    func makeCoordinator() -> Coordinator { Coordinator() }
    func makeUIViewController(context: Context) -> UIViewController { UIViewController() }

    func updateUIViewController(_ vc: UIViewController, context: Context) {
        DispatchQueue.main.async {
            guard let nav = vc.navigationController else { return }
            context.coordinator.attach(to: nav)
        }
    }

    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        private weak var nav: UINavigationController?

        func attach(to nav: UINavigationController) {
            self.nav = nav
            nav.interactivePopGestureRecognizer?.delegate = self
        }

        func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            guard let nav else { return false }
            return nav.viewControllers.count > 1 && nav.transitionCoordinator == nil
        }
    }
}

extension View {
    func enableInteractivePop() -> some View {
        background(InteractivePopEnabler().frame(width: 0, height: 0))
    }
}

/// A failed load, as a row at the top of a list.
struct ErrorRow: View {
    let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(top: 8, bottom: 8, horizontal: 20)
    }
}

/// A failed action, under the form it came from.
struct FormError: View {
    let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.inter(13)).foregroundStyle(Color.tRed).frame(maxWidth: .infinity, alignment: .leading)
    }
}
