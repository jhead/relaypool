import SwiftUI

enum Ink {
    static func shade(_ light: UInt32, _ dark: UInt32, contrastLight: UInt32? = nil, contrastDark: UInt32? = nil) -> Color {
        func color(_ rgb: UInt32) -> NSColor {
            NSColor(srgbRed: CGFloat((rgb >> 16) & 255) / 255,
                    green: CGFloat((rgb >> 8) & 255) / 255,
                    blue: CGFloat(rgb & 255) / 255, alpha: 1)
        }
        return Color(nsColor: NSColor(name: nil) { appearance in
            switch appearance.bestMatch(from: [.accessibilityHighContrastDarkAqua, .accessibilityHighContrastAqua, .darkAqua, .aqua]) {
            case .accessibilityHighContrastDarkAqua: return color(contrastDark ?? dark)
            case .accessibilityHighContrastAqua: return color(contrastLight ?? light)
            case .darkAqua: return color(dark)
            default: return color(light)
            }
        })
    }

    static let canvas = shade(0xf4f5f4, 0x1c1e1d)
    static let card = shade(0xfefefd, 0x292b2a)
    static let line = shade(0xd8dcd9, 0x444946, contrastLight: 0x868f89, contrastDark: 0x828c86)
    static let teal = shade(0x076857, 0x7dddc4, contrastLight: 0x044e40, contrastDark: 0x9aefda)
    static let soft = shade(0xe2f2eb, 0x253d34)
    static let endpointTint = shade(0xcde9dd, 0x274a40)
    static let warning = shade(0x95591c, 0xf2bb7b, contrastLight: 0x75420c, contrastDark: 0xffd4a3)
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

extension View {
    func panelSurface() -> some View {
        let surface = RoundedRectangle(cornerRadius: 11, style: .continuous)
        return background(Ink.card)
            .clipShape(surface)
            .overlay { surface.strokeBorder(Ink.line, lineWidth: 0.8).allowsHitTesting(false) }
    }
}

struct Panel<Content: View>: View {
    @ViewBuilder var content: Content
    var body: some View {
        VStack(alignment: .leading, spacing: 7) { content }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(16)
            .panelSurface()
    }
}

struct EmptyMessage: View {
    let icon: String
    let title: String
    let message: String
    var body: some View {
        HStack(spacing: 14) {
            Image(systemName: icon).font(.system(size: 18, weight: .medium))
                .foregroundStyle(.secondary).frame(width: 38, height: 38)
                .background(.quaternary.opacity(0.65), in: RoundedRectangle(cornerRadius: 9))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(title).font(.headline)
                Text(message).font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }.padding(.vertical, 3).accessibilityElement(children: .combine)
    }
}

struct SectionTitle: View {
    let title: String
    var count: Int? = nil
    var body: some View {
        HStack(spacing: 8) {
            Text(title).font(.title3.weight(.semibold))
            if let count {
                Text(count.formatted()).font(.caption.weight(.medium)).monospacedDigit()
                    .foregroundStyle(.secondary).padding(.horizontal, 6).padding(.vertical, 1)
                    .background(.quaternary.opacity(0.65), in: Capsule())
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }
}

func copyText(_ text: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(text, forType: .string)
}

struct SpendReservation: View {
    let used: Double?
    let reserved: Double?
    let ceiling: Double?
    private func usd(_ value: Double) -> String {
        value.formatted(.currency(code: "USD").precision(.fractionLength(2...6)))
    }
    var body: some View {
        let spent = used.map { usd($0) + " used on key" }
        let held = reserved.flatMap { $0 > 0 ? usd($0) + " pending" : nil }
        let limit = ceiling.map { usd($0) + " local ceiling" }
        Text([spent, held, limit].compactMap { $0 }.joined(separator: " · "))
            .font(.caption.monospacedDigit())
            .foregroundStyle((reserved ?? 0) + (used ?? 0) >= (ceiling ?? .infinity) ? Ink.warning : .secondary)
            .help("OpenRouter reports usage against the key’s current limit. Pending estimates cover active requests and charges awaiting confirmation.")
    }
}

struct ResourceStatus: View {
    let resource: InventoryResource?

    var body: some View {
        HStack(spacing: 5) {
            StatusDot(color: resource?.isPaused == true ? Ink.warning :
                      resource?.online == true ? (resource?.full == true ? Ink.warning : Ink.teal) : .secondary)
            Text(resource?.availability ?? "Offline").font(.callout)
        }.fixedSize().accessibilityElement(children: .combine)
    }
}

struct Capacity: View {
    let resource: InventoryResource
    var body: some View {
        if let capacity = resource.currentCapacity {
            VStack(alignment: .trailing, spacing: 4) {
                Text("\(capacity.active) of \(capacity.limit) in use").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                GeometryReader { rect in
                    Capsule().fill(Ink.line)
                    Capsule().fill(resource.full ? Ink.warning : Ink.teal)
                        .frame(width: rect.size.width * min(1, max(0, CGFloat(capacity.active) / CGFloat(capacity.limit))))
                }.frame(width: 62, height: 3).accessibilityHidden(true)
            }.help(resource.local ? "Current requests being served by this resource" : "Capacity reported by this resource’s device")
        }
    }
}
