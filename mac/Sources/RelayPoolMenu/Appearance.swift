import SwiftUI

enum Ink {
    static func shade(_ light: UInt32, _ dark: UInt32) -> Color {
        func color(_ rgb: UInt32) -> NSColor {
            NSColor(srgbRed: CGFloat((rgb >> 16) & 255) / 255,
                    green: CGFloat((rgb >> 8) & 255) / 255,
                    blue: CGFloat(rgb & 255) / 255, alpha: 1)
        }
        return Color(nsColor: NSColor(name: nil) { appearance in
            appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? color(dark) : color(light)
        })
    }

    static let canvas = shade(0xf3f5f3, 0x141a19)
    static let card = shade(0xffffff, 0x202725)
    static let line = shade(0xdde3df, 0x35403c)
    static let teal = shade(0x026454, 0x70d5b1)
    static let soft = shade(0xe5f3ec, 0x203d31)
    static let warning = shade(0x91571c, 0xe8b378)
}

struct BrandMark: View {
    var size: CGFloat = 32
    var body: some View {
        Canvas { context, rect in
            let s = rect.width / 32
            let a = CGPoint(x: 8 * s, y: 12 * s)
            let b = CGPoint(x: 23 * s, y: 8 * s)
            let c = CGPoint(x: 19 * s, y: 24 * s)
            var links = Path()
            links.move(to: a); links.addLine(to: b); links.addLine(to: c); links.addLine(to: a)
            context.stroke(links, with: .color(.white.opacity(0.8)), lineWidth: 1.4 * s)
            for point in [a, b, c] {
                context.fill(Path(ellipseIn: CGRect(x: point.x - 2.8 * s, y: point.y - 2.8 * s, width: 5.6 * s, height: 5.6 * s)), with: .color(.white))
            }
        }
        .frame(width: size, height: size)
        .background(LinearGradient(colors: [Color(red: 0.13, green: 0.43, blue: 0.34), Color(red: 0.07, green: 0.24, blue: 0.20)], startPoint: .topLeading, endPoint: .bottomTrailing))
        .clipShape(RoundedRectangle(cornerRadius: size * 0.27))
        .accessibilityHidden(true)
    }
}

struct StatusDot: View {
    let color: Color
    var body: some View {
        Circle().fill(color).frame(width: 7, height: 7).accessibilityHidden(true)
    }
}

struct Panel<Content: View>: View {
    @ViewBuilder var content: Content
    var body: some View {
        VStack(alignment: .leading, spacing: 6) { content }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(18)
            .background(Ink.card, in: RoundedRectangle(cornerRadius: 13))
            .overlay(RoundedRectangle(cornerRadius: 13).strokeBorder(Ink.line, lineWidth: 0.8))
    }
}

struct EmptyMessage: View {
    let icon: String
    let title: String
    let message: String
    var body: some View {
        HStack(spacing: 14) {
            Image(systemName: icon).font(.system(size: 21, weight: .light))
                .foregroundStyle(Ink.teal).frame(width: 44, height: 44)
                .background(Ink.soft, in: RoundedRectangle(cornerRadius: 11))
            VStack(alignment: .leading, spacing: 4) {
                Text(title).font(.headline)
                Text(message).font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }.padding(.vertical, 5)
    }
}

struct SectionTitle: View {
    let title: String
    var count: Int? = nil
    var body: some View {
        HStack(spacing: 8) {
            Text(title).font(.system(size: 17, weight: .semibold))
            if let count { Text("\(count)").monospacedDigit().foregroundStyle(.secondary).font(.callout) }
        }
    }
}

func copyText(_ text: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(text, forType: .string)
}

struct SpendReservation: View {
    let reserved: Double?
    let ceiling: Double?
    private func usd(_ value: Double) -> String {
        value.formatted(.currency(code: "USD").precision(.fractionLength(2...6)))
    }
    var body: some View {
        let held = reserved.map { usd($0) + " reserved" } ?? "No holds reported"
        let limit = ceiling.map { " · " + usd($0) + " local ceiling" } ?? ""
        Text(held + limit)
            .font(.caption.monospacedDigit())
            .foregroundStyle((reserved ?? 0) >= (ceiling ?? .infinity) ? Ink.warning : .secondary)
            .help("The router keeps worst-case reservations for today and the previous 32 UTC dates. OpenRouter reports actual charges.")
    }
}

struct Capacity: View {
    let resource: InventoryResource
    var body: some View {
        if resource.online, let maximum = resource.max_concurrent, maximum > 0, let active = resource.in_flight {
            VStack(alignment: .trailing, spacing: 4) {
                Text("\(active) of \(maximum) in use").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                GeometryReader { rect in
                    Capsule().fill(Ink.line)
                    Capsule().fill(resource.full ? Ink.warning : Ink.teal)
                        .frame(width: rect.size.width * min(1, max(0, CGFloat(active) / CGFloat(maximum))))
                }.frame(width: 62, height: 3).accessibilityHidden(true)
            }.help(resource.local ? "Current requests being served by this resource" : "Capacity reported by this resource’s device")
        }
    }
}
