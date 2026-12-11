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

struct ResourceModelSelector: View {
    let selected: [String]
    let catalog: [String]?
    let change: ([String]) -> Void
    @State private var search = ""
    @State private var manualID = ""

    private var manual: String { manualID.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var choices: ModelChoices { ModelChoices(selected: selected, catalog: catalog ?? [], search: search) }
    private var selectedIDs: Set<String> { Set(selected) }

    var body: some View {
        let list = choices
        let picked = selectedIDs
        VStack(alignment: .leading, spacing: 7) {
            if !list.ids.isEmpty {
                TextField("Search models", text: $search)
                HStack {
                    Text("\(selected.count) selected").font(.caption).monospacedDigit().foregroundStyle(.secondary)
                    Spacer()
                    Button(search.isEmpty ? "Select all" : "Select matches") { change(list.selectedWithMatches) }
                        .disabled(list.selectedWithMatches.count > Backend.modelLimit || list.selectedWithMatches.count == selected.count)
                    Button("Clear selection") { change([]) }.disabled(selected.isEmpty)
                }.controlSize(.small)
                if list.selectedWithMatches.count > Backend.modelLimit {
                    Text("Select up to \(Backend.modelLimit) models per resource. Search to narrow this list.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if list.matches.isEmpty {
                    Text("No matching models").font(.caption).foregroundStyle(.secondary)
                } else {
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 0) {
                            ForEach(list.matches, id: \.self) { id in
                                HStack(spacing: 6) {
                                    Toggle(isOn: Binding(get: { picked.contains(id) }, set: { checked in
                                        change(checked ? selected + [id] : selected.filter { $0 != id })
                                    })) {
                                        Text(id).font(.system(.callout, design: .monospaced)).lineLimit(1)
                                    }.toggleStyle(.checkbox).disabled(!picked.contains(id) && picked.count >= Backend.modelLimit).help(id)
                                    Spacer(minLength: 3)
                                    if picked.contains(id), selected.first == id {
                                        Label("Default", systemImage: "star.fill").font(.caption).foregroundStyle(Ink.teal)
                                    } else if picked.contains(id) {
                                        Button { change([id] + selected.filter { $0 != id }) } label: {
                                            Image(systemName: "star")
                                        }.buttonStyle(.plain).help("Make default")
                                        .accessibilityLabel("Make " + id + " the default model")
                                    }
                                }.padding(.horizontal, 7).frame(minHeight: 26)
                            }
                        }
                    }.frame(height: min(CGFloat(list.matches.count) * 26, 170))
                    .background(Ink.canvas, in: RoundedRectangle(cornerRadius: 5))
                }
            }
            HStack {
                TextField("Enter a model ID manually", text: $manualID)
                Button("Add model") {
                    change(selected + [manual])
                    manualID = ""
                }.disabled(manual.isEmpty || manual.utf8.count > 256 || picked.contains(manual) || picked.count >= Backend.modelLimit)
            }
            if !selected.isEmpty {
                Text("All selected models share this backend’s slots, credentials and limits.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }
}

struct ResourceModelsButton: View {
    let models: [String]
    let configured: Bool
    @State private var presented = false
    @State private var search = ""
    @State private var copied: String?
    var body: some View {
        if !models.isEmpty {
            Button { presented.toggle() } label: {
                HStack(spacing: 4) {
                    Text(models[0]).lineLimit(1).truncationMode(.middle)
                    if models.count > 1 {
                        Text("+\(models.count - 1)").monospacedDigit().padding(.horizontal, 4)
                            .background(Ink.soft, in: Capsule())
                    }
                    Image(systemName: "chevron.down").font(.system(size: 8, weight: .semibold))
                }.font(.caption).foregroundStyle(Ink.teal)
            }.buttonStyle(.plain)
            .accessibilityLabel("\(models.count) models, default \(models[0])")
            .help(configured ? "Inspect configured models" : "Inspect available models and copy selectors")
            .popover(isPresented: $presented) {
                VStack(alignment: .leading, spacing: 8) {
                    Text(configured ? "Configured models" : "Available models").font(.headline)
                    if models.count > 6 { TextField("Search models", text: $search) }
                    let ids = models.filter { search.isEmpty || $0.localizedCaseInsensitiveContains(search) }
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 5) {
                            ForEach(ids, id: \.self) { id in
                                HStack(spacing: 7) {
                                    Text(id).font(.system(.callout, design: .monospaced)).textSelection(.enabled).lineLimit(2)
                                    Spacer()
                                    if models.first == id {
                                        Image(systemName: "star.fill").foregroundStyle(Ink.teal).accessibilityLabel("Default model")
                                    }
                                    Button {
                                        copyText("pool:auto:" + id)
                                        copied = id
                                    } label: { Image(systemName: copied == id ? "checkmark" : "doc.on.doc") }
                                        .buttonStyle(.plain).help("Copy exact model selector for auto")
                                        .accessibilityLabel("Copy exact model selector for " + id)
                                }.padding(.vertical, 2)
                            }
                        }
                        if ids.isEmpty { Text("No matching models").foregroundStyle(.secondary).font(.caption) }
                    }.frame(height: min(max(30, CGFloat(ids.count) * 30), 220))
                }.padding(13).frame(width: 360)
            }.onChange(of: presented) { _, open in if !open { search = ""; copied = nil } }
        }
    }
}
