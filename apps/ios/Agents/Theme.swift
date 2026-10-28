import SwiftUI

/// Apple's dark appearance (iOS 27): system backgrounds, labels and colours, plus the
/// Messages bubble colours. Matches agents.hanzpo.com.
extension Color {
    init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }

    // systemBackground and the elevated greys
    static let bgSidebar = Color(hex: 0x000000)
    static let bg = Color(hex: 0x000000)
    static let surface = Color(hex: 0x1C1C1E)
    static let surface2 = Color(hex: 0x2C2C2E)
    static let surface3 = Color(hex: 0x3A3A3C)
    static let line = Color(hex: 0x38383A)
    // label, a softer label, secondaryLabel, tertiaryLabel
    static let fgStrong = Color.white
    static let fg = Color(red: 235 / 255, green: 235 / 255, blue: 245 / 255, opacity: 0.86)
    static let fg2 = Color(red: 235 / 255, green: 235 / 255, blue: 245 / 255, opacity: 0.6)
    static let fg3 = Color(red: 235 / 255, green: 235 / 255, blue: 245 / 255, opacity: 0.38)
    // system colours, dark appearance (the old names stay so every view keeps working)
    static let gRed = Color(hex: 0xFF453A)
    static let gOrange = Color(hex: 0xFF9F0A)
    static let gYellow = Color(hex: 0xFFD60A)
    static let gGreen = Color(hex: 0x30D158)
    static let gAqua = Color(hex: 0x64D2FF)
    static let gBlue = Color(hex: 0x0A84FF)
    static let gPurple = Color(hex: 0xBF5AF2)
    static let gGrey = Color(hex: 0x8E8E93)
    static let termBg = Color(hex: 0x0A0A0A)
    static let accent = Color(hex: 0x0A84FF)
    // Messages
    static let imsgBlue = Color(hex: 0x0B84FE)
    static let imsgGrey = Color(hex: 0x262628)
    static let imsgLink = Color(hex: 0x4CA5FF)
}

extension Status {
    var color: Color {
        switch self {
        case .queued: .gGrey
        case .running: .gBlue
        case .blocked: .gYellow
        case .awaiting: .gPurple
        case .done: .gGreen
        case .failed: .gRed
        case .stopped: .fg3
        }
    }
}

/// Linear-style status glyph, the same shapes as the web board: the shape carries the state.
struct StatusIcon: View {
    let status: Status
    var size: CGFloat = 14
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack {
            glyph(status.color)
                .id(status)
                // A state change morphs: the old glyph shrinks away as the new one pops in.
                .transition(.scale(scale: 0.4).combined(with: .opacity))
        }
        .animation(reduceMotion ? nil : .bouncy(duration: 0.35), value: status)
        .frame(width: size, height: size)
        .accessibilityLabel(status.word)
    }

    @ViewBuilder private func glyph(_ c: Color) -> some View {
        ZStack {
            switch status {
            case .queued:
                Circle().strokeBorder(c, style: StrokeStyle(lineWidth: size * 0.11, dash: [size * 0.16, size * 0.13]))
            case .running:
                Circle().strokeBorder(c, lineWidth: size * 0.11)
                // The half-fill turns slowly, so work in progress reads as alive.
                HalfCircle().fill(c).padding(size * 0.25)
                    .phaseAnimator(reduceMotion ? [0.0] : [0.0, 360.0]) { v, angle in
                        v.rotationEffect(.degrees(angle))
                    } animation: { angle in
                        angle == 0 ? nil : .linear(duration: 2.4)
                    }
            case .awaiting:
                Circle().strokeBorder(c, lineWidth: size * 0.11)
                Circle().fill(c).padding(size * 0.31)
            case .blocked:
                Circle().fill(c)
                Image(systemName: "exclamationmark").font(.system(size: size * 0.6, weight: .heavy)).foregroundStyle(Color.black)
            case .done:
                Circle().fill(c)
                Image(systemName: "checkmark").font(.system(size: size * 0.5, weight: .heavy)).foregroundStyle(Color.white)
            case .failed, .stopped:
                Circle().fill(c)
                Image(systemName: "xmark").font(.system(size: size * 0.45, weight: .heavy)).foregroundStyle(Color.white)
            }
        }
    }
}

struct HalfCircle: Shape {
    func path(in r: CGRect) -> Path {
        var p = Path()
        p.move(to: CGPoint(x: r.midX, y: r.minY))
        p.addArc(center: CGPoint(x: r.midX, y: r.midY), radius: r.width / 2, startAngle: .degrees(-90), endAngle: .degrees(90), clockwise: false)
        p.closeSubpath()
        return p
    }
}

struct Lozenge: View {
    let status: Status
    var body: some View {
        HStack(spacing: 5) {
            StatusIcon(status: status, size: 11)
            Text(status.word).font(.caption.weight(.semibold))
        }
        .foregroundStyle(status.color)
        .contentTransition(.interpolate)
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(status.color.opacity(0.16), in: Capsule())
        .animation(.smooth(duration: 0.3), value: status)
    }
}

struct Chip: View {
    let text: String
    var icon: String?
    var body: some View {
        HStack(spacing: 4) {
            if let icon { Image(systemName: icon).font(.caption2) }
            Text(text).font(.caption).lineLimit(1)
        }
        .foregroundStyle(Color.fg2)
        .padding(.horizontal, 7)
        .padding(.vertical, 2)
        .background(Color(red: 120 / 255, green: 120 / 255, blue: 128 / 255, opacity: 0.24), in: RoundedRectangle(cornerRadius: 6))
    }
}

extension PullRequest {
    var color: Color {
        switch state {
        case "open": .gGreen
        case "merged": .gPurple
        case "closed": .gRed
        default: .gGrey
        }
    }
}

/// A pull request's icon, coloured by its state as on GitHub.
struct PRIcon: View {
    let pr: PullRequest
    var body: some View {
        Image(systemName: pr.merged ? "arrow.triangle.merge" : "arrow.triangle.pull").foregroundStyle(pr.color)
    }
}

/// The PR's checks as a shape: tick, cross or clock.
struct ChecksIcon: View {
    let pr: PullRequest
    var body: some View {
        switch pr.liveChecks {
        case "passing": Image(systemName: "checkmark").foregroundStyle(Color.gGreen)
        case "failing": Image(systemName: "xmark").foregroundStyle(Color.gRed)
        case "pending": Image(systemName: "clock").foregroundStyle(Color.gYellow)
        default: EmptyView()
        }
    }
}

struct PRChip: View {
    let pr: PullRequest
    var body: some View {
        HStack(spacing: 4) {
            PRIcon(pr: pr)
            Text("#\(pr.number)").foregroundStyle(Color.fg)
            ChecksIcon(pr: pr)
        }
        .font(.caption2.weight(.semibold))
        .padding(.horizontal, 7)
        .padding(.vertical, 2)
        .background(Color(red: 120 / 255, green: 120 / 255, blue: 128 / 255, opacity: 0.24), in: RoundedRectangle(cornerRadius: 6))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("Pull request \(pr.number), \(pr.words)")
    }
}

/// Claude's and neo's replies are markdown; render inline markdown and keep line breaks.
func markdown(_ s: String) -> AttributedString {
    (try? AttributedString(markdown: s, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))) ?? AttributedString(s)
}

extension View {
    /// Hides the tab bar while something is pushed on this navigation stack: a conversation
    /// or task page gets the whole screen. Applied to the stack and driven by its path, so the
    /// bar goes as the push starts and comes back as the pop starts. Hidden from inside the
    /// pushed view instead, iOS only brought it back after the pop had finished, a beat late.
    func tabBarHiddenWhenPushed(_ pushed: Bool) -> some View {
        toolbarVisibility(pushed ? .hidden : .visible, for: .tabBar)
            .animation(.smooth(duration: 0.3), value: pushed)
    }
}
