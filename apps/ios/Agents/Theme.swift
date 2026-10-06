import SwiftUI

/// Gruvbox Material over the Hanz Po warm near-black, matching agents.hanzpo.com.
extension Color {
    init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }

    static let bgSidebar = Color(hex: 0x1C1A17)
    static let bg = Color(hex: 0x221F1B)
    static let surface = Color(hex: 0x2A2723)
    static let surface2 = Color(hex: 0x32302B)
    static let surface3 = Color(hex: 0x3C3833)
    static let line = Color(hex: 0x3A3631)
    static let fgStrong = Color(hex: 0xEBDBB2)
    static let fg = Color(hex: 0xD4BE98)
    static let fg2 = Color(hex: 0xA89984)
    static let fg3 = Color(hex: 0x8A7F72)
    static let gRed = Color(hex: 0xEA6962)
    static let gOrange = Color(hex: 0xE78A4E)
    static let gYellow = Color(hex: 0xD8A657)
    static let gGreen = Color(hex: 0xA9B665)
    static let gAqua = Color(hex: 0x89B482)
    static let gBlue = Color(hex: 0x7DAEA3)
    static let gPurple = Color(hex: 0xD3869B)
    static let gGrey = Color(hex: 0x928374)
    static let termBg = Color(hex: 0x181613)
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
                Image(systemName: "exclamationmark").font(.system(size: size * 0.6, weight: .heavy)).foregroundStyle(Color.bg)
            case .done:
                Circle().fill(c)
                Image(systemName: "checkmark").font(.system(size: size * 0.5, weight: .heavy)).foregroundStyle(Color.bg)
            case .failed, .stopped:
                Circle().fill(c)
                Image(systemName: "xmark").font(.system(size: size * 0.45, weight: .heavy)).foregroundStyle(Color.bg)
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
        .background(status.color.opacity(0.14), in: RoundedRectangle(cornerRadius: 5))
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
        .padding(.horizontal, 6)
        .padding(.vertical, 2)
        .background(Color.surface3, in: RoundedRectangle(cornerRadius: 4))
    }
}

/// Claude's and neo's replies are markdown; render inline markdown and keep line breaks.
func markdown(_ s: String) -> AttributedString {
    (try? AttributedString(markdown: s, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))) ?? AttributedString(s)
}
