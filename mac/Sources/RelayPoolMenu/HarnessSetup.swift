import SwiftUI

struct Harness: Decodable, Identifiable {
    let id, name, path, state, note, command, snippet, revision: String
    let installed_model: String?
    var separate: Bool { id == "codex" || id == "claude" }
    var label: String {
        switch state {
        case "ready": "Detected"
        case "installed": "Added"
        case "existing": "Existing setup"
        case "missing": "Copy setup"
        default: "Manual setup"
        }
    }
    var symbol: String {
        switch id {
        case "codex": "terminal"
        case "claude": "sun.max"
        case "opencode": "chevron.left.forwardslash.chevron.right"
        default: "paperplane"
        }
    }
    var tint: Color {
        switch id {
        case "codex": .blue
        case "claude": .orange
        case "opencode": Ink.teal
        default: .purple
        }
    }
    var protocolName: String {
        switch id {
        case "codex": "Responses"
        case "claude": "Messages"
        default: "Chat Completions"
        }
    }

    // Use the packaged CLI directly. The local HTTP API cannot edit other apps' files.
    static func run(_ args: [String], binary: URL? = nil, environment: [String: String]? = nil) async throws -> Data {
        let executable = binary ?? Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/relaypool")
        return try await Task.detached(priority: .userInitiated) {
            let process = Process()
            process.executableURL = executable
            process.arguments = ["harness"] + args
            process.environment = environment ?? ProcessInfo.processInfo.environment
            let pipe = Pipe()
            process.standardOutput = pipe
            process.standardError = pipe
            try process.run()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            guard process.terminationStatus == 0 else {
                throw LocalError.message(String(decoding: data.prefix(512), as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines))
            }
            return data
        }.value
    }
    static func list(_ model: String) async throws -> [Harness] {
        try JSONDecoder().decode([Harness].self, from: await run(["list", "--model", model]))
    }
}

struct HarnessPanel: View {
    @ObservedObject var router: Router
    @State private var items = [Harness]()
    @State private var selection: Harness?
    @State private var problem: String?
    @State private var revision = 0

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                SectionTitle(title: "Connect a client")
                Spacer()
                Button { revision += 1 } label: { Image(systemName: "arrow.clockwise") }
                    .buttonStyle(.borderless).accessibilityLabel("Check client configurations again")
                    .help("Check client configurations again")
            }
            if let problem {
                Text(problem).font(.callout).foregroundStyle(Ink.warning)
            } else if items.isEmpty {
                ProgressView().controlSize(.small)
            } else {
                HarnessChoices(items: items) { selection = $0 }
            }
        }
        .task(id: revision) {
            do {
                let next = try await Harness.list("auto")
                if !Task.isCancelled { items = next; problem = nil }
            } catch {
                if !Task.isCancelled { problem = "Open the packaged RelayPool app to set up clients." }
            }
        }
        .sheet(item: $selection, onDismiss: { revision += 1 }) { item in
            HarnessSheet(router: router, initial: item)
        }
    }
}

struct HarnessChoices: View {
    let items: [Harness]
    let select: (Harness) -> Void
    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 168), spacing: 8)], spacing: 8) {
            ForEach(items) { item in
                Button { select(item) } label: {
                    HStack(spacing: 9) {
                        Image(systemName: item.symbol).font(.system(size: 15, weight: .semibold))
                            .frame(width: 29, height: 29).foregroundStyle(item.tint)
                            .background(item.tint.opacity(0.1), in: RoundedRectangle(cornerRadius: 8))
                        VStack(alignment: .leading, spacing: 3) {
                            Text(item.name).font(.callout.weight(.semibold)).lineLimit(1)
                            Text(item.label).font(.caption)
                                .foregroundStyle(["existing", "installed"].contains(item.state) ? Ink.teal : Color.secondary)
                        }
                        Spacer(minLength: 0)
                        Image(systemName: "chevron.right").font(.caption2).foregroundStyle(.secondary)
                    }
                    .padding(11)
                    .background(Ink.card, in: RoundedRectangle(cornerRadius: 12))
                    .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Ink.line))
                    .contentShape(Rectangle())
                }.buttonStyle(.plain).help("Set up " + item.name)
            }
        }
    }
}

struct HarnessSheet: View {
    @ObservedObject var router: Router
    @State private var item: Harness
    @State private var model: String
    @State private var problem: String?
    @State private var copied = ""
    @State private var busy = false
    @State private var ready = false
    @Environment(\.dismiss) private var dismiss

    init(router: Router, initial: Harness) {
        self.router = router
        _item = State(initialValue: initial)
        _model = State(initialValue: initial.installed_model ?? "auto")
    }

    private var pools: [String] { ["auto"] + (router.config?.pools.map(\.name) ?? []) }
    private var models: [String] {
        Set(router.resources.flatMap(\.availableModels)).sorted().map {
            pools.contains($0) || $0.hasPrefix("pool:") ? "pool:auto:" + $0 : $0
        }.filter { $0.utf8.count <= 256 && $0.rangeOfCharacter(from: CharacterSet(charactersIn: "{}$")) == nil }
    }
    private func copy(_ title: String, _ text: String) -> some View {
        Button {
            copyText(text)
            copied = title
        } label: {
            Label(copied == title ? "Copied" : title, systemImage: copied == title ? "checkmark" : "doc.on.doc")
        }.disabled(!ready || busy)
    }
    private func reload(_ selected: String) async {
        do {
            let list = try await Harness.list(selected)
            guard !Task.isCancelled, model == selected, let next = list.first(where: { $0.id == item.id }) else { return }
            item = next
            ready = true
            problem = nil
        } catch {
            if !Task.isCancelled { problem = error.localizedDescription }
        }
    }
    private func apply() {
        busy = true
        Task {
            defer { busy = false }
            do {
                let action = item.state == "installed" ? "remove" : "add"
                _ = try await Harness.run([action, item.id, "--model", model, "--revision", item.revision])
                await reload(model)
            } catch {
                let message = error.localizedDescription
                await reload(model)
                problem = message
            }
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 10) {
                Image(systemName: item.symbol).font(.title2).foregroundStyle(item.tint)
                Text(item.name).font(.title2.weight(.semibold))
                Spacer()
                Text(item.protocolName).font(.callout).foregroundStyle(.secondary)
            }
            if item.state == "installed" {
                LabeledContent("Installed model or pool", value: model)
            } else {
                Picker("Model or pool", selection: Binding(get: { model }, set: { if $0 != model { ready = false; model = $0 } })) {
                    Section("Routing pools") { ForEach(pools, id: \.self) { Text($0).tag($0) } }
                    if !models.isEmpty {
                        Section("Models") { ForEach(models, id: \.self) { Text($0).tag($0) } }
                    }
                    if !pools.contains(model) && !models.contains(model) { Text(model).tag(model) }
                }.disabled(busy)
            }
            VStack(alignment: .leading, spacing: 5) {
                Text((item.path as NSString).abbreviatingWithTildeInPath)
                    .font(.system(.callout, design: .monospaced)).textSelection(.enabled)
                Text(item.note).foregroundStyle(.secondary).font(.callout)
            }
            ScrollView([.vertical, .horizontal]) {
                Text(item.snippet).font(.system(.callout, design: .monospaced)).textSelection(.enabled).padding(12)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Ink.card, in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Ink.line))
            HStack {
                copy("Copy config", item.snippet)
                Spacer()
                if item.state == "installed" {
                    Button("Remove", role: .destructive, action: apply).disabled(!ready || busy)
                } else if item.state == "ready" {
                    Button(item.separate ? "Add profile" : "Add provider", action: apply)
                        .buttonStyle(.borderedProminent).disabled(!ready || busy)
                }
            }
            if item.state != "existing" {
                Divider()
                HStack {
                    Text(item.command).font(.system(.callout, design: .monospaced))
                        .textSelection(.enabled).lineLimit(3).truncationMode(.middle).help(item.command)
                    Spacer()
                    copy("Copy command", item.command).fixedSize()
                }
            }
            Text(item.separate ? "Text and client tools use a local adapter. Choose a trusted pool because its servers can see prompts and code." : "Use a trusted, tool-capable model. Its server can see your prompts and code. Start a new session after setup.")
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            if let problem { Text(problem).foregroundStyle(Ink.warning).font(.callout) }
            HStack {
                if busy { ProgressView().controlSize(.small) }
                Spacer()
                Button("Done") { dismiss() }.keyboardShortcut(.defaultAction).disabled(busy)
            }
        }
        .padding(20).frame(minWidth: 500, idealWidth: 560, minHeight: 480, idealHeight: 590)
        .tint(Ink.teal).interactiveDismissDisabled(busy)
        .task(id: model) { copied = ""; await reload(model) }
        .task(id: copied) {
            guard !copied.isEmpty else { return }
            do { try await Task.sleep(for: .seconds(2)); copied = "" } catch {}
        }
    }
}
