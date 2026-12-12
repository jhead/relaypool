import SwiftUI

struct ModelChoices {
    let ids: [String]
    let matches: [String]
    let selectedWithMatches: [String]

    init(selected: [String], catalog: [String], search: String) {
        ids = Backend.distinctModels(catalog + selected)
        let term = search.trimmingCharacters(in: .whitespacesAndNewlines)
        matches = term.isEmpty ? ids : ids.filter { $0.localizedCaseInsensitiveContains(term) }
        selectedWithMatches = Backend.distinctModels(selected + matches)
    }
}

private struct ModelSearchField: View {
    @Binding var text: String
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass").foregroundStyle(.secondary).accessibilityHidden(true)
            TextField("Search models", text: $text)
                .labelsHidden().textFieldStyle(.plain).focused($focused)
                .accessibilityLabel("Search models")
            if !text.isEmpty {
                Button {
                    text = ""
                    focused = true
                } label: { Image(systemName: "xmark.circle.fill") }
                .buttonStyle(.borderless).foregroundStyle(.secondary)
                .help("Clear search").accessibilityLabel("Clear model search")
            }
        }
        .padding(.horizontal, 8).padding(.vertical, 6)
        .background(.background, in: RoundedRectangle(cornerRadius: 6))
        .overlay {
            RoundedRectangle(cornerRadius: 6)
                .strokeBorder(focused ? Ink.teal : Ink.line, lineWidth: focused ? 2 : 1)
                .allowsHitTesting(false)
        }
    }
}

struct ResourceModelSelector: View {
    let selected: [String]
    let catalog: [String]?
    let change: ([String]) -> Void
    @State private var search = ""
    @State private var manualID = ""
    @State private var onlySelected = false

    private var manual: String { manualID.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var canAdd: Bool {
        !manual.isEmpty && manual.utf8.count <= 256 && !selected.contains(manual) && selected.count < Backend.modelLimit
    }

    private func addManualModel() {
        guard canAdd else { return }
        change(selected + [manual])
        manualID = ""
        search = ""
    }

    var body: some View {
        let choices = ModelChoices(selected: selected, catalog: catalog ?? [], search: search)
        let picked = Set(selected)
        let matches = onlySelected ? choices.matches.filter(picked.contains) : choices.matches

        VStack(alignment: .leading, spacing: 9) {
            if !choices.ids.isEmpty {
                ModelSearchField(text: $search)
                HStack(spacing: 8) {
                    Toggle(isOn: $onlySelected) {
                        Text("Selected (\(selected.count))").monospacedDigit()
                    }.toggleStyle(.button)
                    .help("Show only selected models")
                    Spacer(minLength: 4)
                    if !onlySelected {
                        Button(search.isEmpty ? "Select all" : "Select matches") { change(choices.selectedWithMatches) }
                            .disabled(choices.selectedWithMatches.count > Backend.modelLimit || choices.selectedWithMatches.count == picked.count)
                    }
                    Button("Clear selection") { change([]) }.disabled(selected.isEmpty)
                }.controlSize(.small)
                if choices.selectedWithMatches.count > Backend.modelLimit && !onlySelected {
                    Text("Select up to \(Backend.modelLimit) models. Search to narrow the list.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if matches.isEmpty {
                    Text(onlySelected && picked.isEmpty ? "No models selected" : "No matching models")
                        .font(.callout).foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, minHeight: 44)
                } else {
                    ScrollView {
                        LazyVStack(spacing: 0) {
                            ForEach(matches, id: \.self) { id in
                                HStack(spacing: 8) {
                                    Toggle(isOn: Binding(get: { picked.contains(id) }, set: { checked in
                                        change(checked ? selected + [id] : selected.filter { $0 != id })
                                    })) {
                                        Text(id).font(.system(.callout, design: .monospaced))
                                            .lineLimit(1).truncationMode(.middle)
                                    }
                                    .toggleStyle(.checkbox)
                                    .disabled(!picked.contains(id) && picked.count >= Backend.modelLimit)
                                    .help(id)
                                    Spacer(minLength: 0)
                                    if selected.first == id {
                                        Label("Default", systemImage: "star.fill")
                                            .font(.caption).foregroundStyle(Ink.teal).fixedSize()
                                    } else if picked.contains(id) {
                                        Button { change([id] + selected.filter { $0 != id }) } label: {
                                            Image(systemName: "star").frame(width: 22, height: 22)
                                        }.buttonStyle(.borderless).help("Make default")
                                        .accessibilityLabel("Make " + id + " the default model")
                                    }
                                }.padding(.horizontal, 9).frame(minHeight: 30)
                            }
                        }
                    }
                    .frame(height: min(CGFloat(matches.count) * 30, 180))
                    .background(.background, in: RoundedRectangle(cornerRadius: 6))
                    .overlay { RoundedRectangle(cornerRadius: 6).strokeBorder(Ink.line).allowsHitTesting(false) }
                }
            }
            HStack {
                TextField("Enter a model ID manually", text: $manualID)
                    .labelsHidden().textFieldStyle(.roundedBorder).accessibilityLabel("Manual model ID")
                    .onSubmit(addManualModel)
                Button("Add model", action: addManualModel).disabled(!canAdd)
            }
            if !selected.isEmpty {
                Text("Selected models share this backend’s slots, credentials and limits.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }
}

struct ResourceModelsButton: View {
    let models: [String]
    let configured: Bool
    @State private var presented = false

    var body: some View {
        if let first = models.first {
            Button { presented = true } label: {
                HStack(spacing: 4) {
                    Text(first).lineLimit(1).truncationMode(.middle)
                    if models.count > 1 {
                        Text("+\(models.count - 1)").monospacedDigit().padding(.horizontal, 4)
                            .background(Ink.soft, in: Capsule()).fixedSize()
                    }
                    Image(systemName: "chevron.down").imageScale(.small)
                }.font(.caption).foregroundStyle(Ink.teal).contentShape(Rectangle())
            }.buttonStyle(.plain)
            .accessibilityLabel("\(models.count) models, default \(first)")
            .help(configured ? "Inspect configured models" : "Inspect available models and copy selectors")
            .popover(isPresented: $presented) { ModelPopover(models: models, configured: configured) }
        }
    }
}

private struct ModelPopover: View {
    let models: [String]
    let configured: Bool
    @State private var search = ""
    @State private var copied: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        let matches = models.filter { query.isEmpty || $0.localizedCaseInsensitiveContains(query) }
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(configured ? "Configured models" : "Available models")
                    .font(.headline).accessibilityAddTraits(.isHeader)
                Spacer()
                Button { dismiss() } label: { Image(systemName: "xmark.circle.fill") }
                    .buttonStyle(.borderless).foregroundStyle(.secondary)
                    .accessibilityLabel("Close models").help("Close")
            }
            if models.count > 6 || !search.isEmpty { ModelSearchField(text: $search) }
            Divider()
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    ForEach(matches, id: \.self) { id in
                        HStack(spacing: 8) {
                            Text(id).font(.system(.callout, design: .monospaced))
                                .textSelection(.enabled).lineLimit(2).truncationMode(.middle).help(id)
                            Spacer(minLength: 0)
                            if models.first == id {
                                Image(systemName: "star.fill").font(.caption).foregroundStyle(Ink.teal)
                                    .accessibilityLabel("Default model").help("Default model")
                            }
                            Button {
                                copyText("pool:auto:" + id)
                                copied = id
                            } label: {
                                Image(systemName: copied == id ? "checkmark" : "doc.on.doc")
                                    .frame(width: 24, height: 24)
                            }.buttonStyle(.borderless)
                            .help(copied == id ? "Copied" : "Copy exact model selector for auto")
                            .accessibilityLabel(copied == id ? "Copied selector for " + id : "Copy exact model selector for " + id)
                        }.frame(minHeight: 31)
                    }
                    if matches.isEmpty {
                        Text("No matching models").font(.callout).foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, minHeight: 36)
                    }
                }
            }
            .frame(maxHeight: min(max(36, CGFloat(matches.count) * 42), 230))
            .fixedSize(horizontal: false, vertical: true)
        }
        .padding(14).frame(width: 355)
        .task(id: copied) {
            guard copied != nil else { return }
            do { try await Task.sleep(for: .seconds(2)); copied = nil } catch {}
        }
    }
}
