import SwiftUI

struct ResourceCatalog: View {
    let endpoints: [LocalEndpoint]
    let searching: Bool
    let problem: String?
    let refresh: () -> Void
    let choose: (Backend, BackendCatalog?) -> Void
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text("Add a resource").font(.title.weight(.semibold)).accessibilityAddTraits(.isHeader)
                .padding(.horizontal, 24).padding(.top, 20)
            Text("Choose a server, then select the models you want to use.")
                .foregroundStyle(.secondary).padding(.horizontal, 24).padding(.top, 4)
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    HStack {
                        Label("On this Mac", systemImage: "laptopcomputer").font(.headline)
                        Spacer()
                        if searching { ProgressView().controlSize(.small) }
                        Button(action: refresh) { Label("Scan again", systemImage: "arrow.clockwise") }
                            .buttonStyle(.borderless).controlSize(.small).disabled(searching)
                    }
                    if let problem {
                        Text(problem).font(.callout).foregroundStyle(Ink.warning)
                    }
                    if endpoints.isEmpty && searching {
                        Text("Checking local model servers…").foregroundStyle(.secondary).frame(minHeight: 100)
                    }
                    ForEach(endpoints.filter(\.detected) + endpoints.filter { !$0.detected }) { item in
                        localRow(item)
                    }
                    Label("Other connections", systemImage: "network").font(.headline).padding(.top, 10)
                    CatalogRow(name: "OpenAI", detail: "Use an API key for Responses and Chat Completions",
                               symbol: "cloud", tint: Ink.teal) {
                        choose(.openAI(), nil)
                    }
                    CatalogRow(name: "OpenRouter", detail: "Hosted models with spending and rate limits",
                               symbol: "arrow.triangle.branch", tint: .indigo) {
                        choose(.openRouter(), nil)
                    }
                    CatalogRow(name: "OpenAI-compatible endpoint", detail: "Custom URL, private server or hosted API",
                               symbol: "link", tint: Ink.teal) {
                        choose(Backend(), nil)
                    }
                }.padding(.horizontal, 24).padding(.vertical, 20)
            }
            Divider()
            HStack {
                Text("Local discovery uses no API keys.").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
            }.padding(16)
        }
        .frame(minWidth: 460, idealWidth: 510, maxWidth: 640, minHeight: 380, idealHeight: 625, maxHeight: 760)
        .background(Color(nsColor: .windowBackgroundColor)).tint(Ink.teal)
    }

    private func localRow(_ item: LocalEndpoint) -> some View {
        let icon: (String, Color)
        switch item.engine {
        case "ollama": icon = ("cube", Ink.teal)
        case "lmstudio": icon = ("waveform", .purple)
        case "llama.cpp": icon = ("terminal", .blue)
        default: icon = ("cpu", Ink.teal)
        }
        let count = item.models.count == 1 ? "1 model" : "\(item.models.count) models"
        let location = URL(string: item.base_url)?.port.map { "Port \($0)" } ?? item.base_url
        let detail = location + "  ·  " + (item.detected ? count : "Not detected")
        return CatalogRow(name: item.name, detail: detail, symbol: icon.0, tint: icon.1,
                          status: item.configured ? "Added" : item.detected ? "Detected" : "Set up",
                          live: item.detected, added: item.configured) {
            choose(item.draft, item.detected ? BackendCatalog(base_url: item.base_url, models: item.models) : nil)
        }.help(item.configured ? "Manage this server in This device" : item.base_url)
    }
}

private struct CatalogRow: View {
    let name: String
    let detail: String
    let symbol: String
    let tint: Color
    var status: String?
    var live = false
    var added = false
    let action: () -> Void
    @State private var hovered = false

    var body: some View {
        if added {
            content
        } else {
            Button(action: action) { content }
                .buttonStyle(.plain).onHover { hovered = $0 }
        }
    }

    private var content: some View {
        HStack(spacing: 12) {
            Image(systemName: symbol).font(.system(size: 17, weight: .medium))
                .foregroundStyle(.white).frame(width: 36, height: 36)
                .background(tint.gradient, in: RoundedRectangle(cornerRadius: 10))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                Text(name).font(.headline).lineLimit(1)
                Text(detail).font(.callout).foregroundStyle(.secondary).lineLimit(2)
            }
            Spacer(minLength: 4)
            if let status {
                HStack(spacing: 5) {
                    if live { Circle().fill(Ink.teal).frame(width: 6, height: 6) }
                    Text(status)
                }.font(.caption.weight(.medium)).foregroundStyle(live ? Ink.teal : Color.secondary)
            }
            Image(systemName: added ? "checkmark.circle.fill" : "chevron.right")
                .foregroundStyle(added ? Ink.teal : Color.secondary).accessibilityHidden(true)
        }
        .padding(12).background(Ink.card, in: RoundedRectangle(cornerRadius: 13))
        .overlay { RoundedRectangle(cornerRadius: 13).strokeBorder(hovered && !added ? Ink.teal : Ink.line) }
        .contentShape(Rectangle())
    }
}
