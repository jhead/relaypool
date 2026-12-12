import SwiftUI

struct CheckConnectionButton: View {
    let router: Router
    let resourceID: String
    let name: String
    @State private var presented = false

    var body: some View {
        Button("Check connection") { presented = true }
            .font(.caption).buttonStyle(.link)
            .help("Check \(name) from this Mac")
            .accessibilityLabel("Check connection to \(name) from this Mac")
            .popover(isPresented: $presented) {
                ConnectionCheck(router: router, resourceID: resourceID, name: name)
            }
    }
}

private struct ConnectionCheck: View {
    let router: Router
    let resourceID: String
    let name: String
    @State private var attempt = 0
    @State private var result: ReachabilityResult?
    @State private var failure: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline) {
                Text(name).font(.headline).lineLimit(2).help(name)
                Spacer(minLength: 6)
                Button { dismiss() } label: { Image(systemName: "xmark.circle.fill") }
                    .buttonStyle(.borderless).foregroundStyle(.secondary)
                    .accessibilityLabel("Close connection check").help("Close")
            }
            Divider()
            if let result {
                Label(result.reachable ? "Reachable from this Mac" : "Unreachable from this Mac",
                      systemImage: result.reachable ? "checkmark.circle" : "xmark.circle")
                    .font(.callout.weight(.semibold))
                if !result.detail.isEmpty {
                    Text(result.detail).font(.callout).textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if !result.transport.isEmpty {
                    LabeledContent("Transport", value: result.transport)
                        .font(.caption).foregroundStyle(.secondary)
                }
                if let path = result.pathDescription, !path.isEmpty {
                    LabeledContent("Path", value: path).font(.caption).foregroundStyle(.secondary)
                }
                let time = result.checkedDate?.formatted(date: .abbreviated, time: .standard) ?? result.checked_at
                LabeledContent("Checked", value: time).font(.caption).foregroundStyle(.secondary)
            } else if let failure {
                Label("Check failed on this Mac", systemImage: "exclamationmark.circle").font(.callout.weight(.semibold))
                Text(failure).font(.callout).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
            } else {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Checking from this Mac…").font(.callout)
                }
            }
            if result != nil || failure != nil {
                Button("Check again") {
                    result = nil
                    failure = nil
                    attempt += 1
                }
            }
        }
        .padding(14).frame(width: 310)
        .task(id: attempt) {
            do {
                let report = try await router.checkConnection(to: resourceID)
                if !Task.isCancelled { result = report }
            } catch {
                if !Task.isCancelled { failure = error.localizedDescription }
            }
        }
    }
}
