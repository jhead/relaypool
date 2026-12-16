import SwiftUI

private struct SheetFrame<Fields: View>: View {
    let title: String
    let saveTitle: String
    var idealHeight: CGFloat = 520
    let valid: Bool
    let save: () async throws -> Void
    @ViewBuilder var fields: Fields
    @State private var saving = false
    @State private var error: String?
    @Environment(\.dismiss) private var dismiss
    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(title).font(.title2.weight(.semibold)).accessibilityAddTraits(.isHeader)
                .padding(.horizontal, 22).padding(.vertical, 16)
            Divider()
            Form { fields }
                .formStyle(.grouped)
                .disabled(saving)
            if let error {
                Label(error, systemImage: "exclamationmark.triangle")
                    .font(.callout).foregroundStyle(Ink.warning).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 20).padding(.vertical, 8)
            }
            Divider()
            HStack {
                if saving { ProgressView().controlSize(.small) }
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction).disabled(saving)
                Button(saveTitle) {
                    error = nil
                    saving = true
                    Task {
                        do { try await save(); dismiss() }
                        catch { self.error = error.localizedDescription }
                        saving = false
                    }
                }.keyboardShortcut(.defaultAction).disabled(!valid || saving)
            }.padding(15)
        }
        .frame(minWidth: 420, idealWidth: 490, maxWidth: 640, minHeight: 320, idealHeight: idealHeight, maxHeight: 760)
        .background(Color(nsColor: .windowBackgroundColor))
        .tint(Ink.teal).interactiveDismissDisabled(saving)
    }
}

private struct Field<Control: View>: View {
    let title: String
    @ViewBuilder var control: Control
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(title).font(.callout.weight(.semibold)).accessibilityHidden(true)
            control.labelsHidden().accessibilityLabel(title)
        }
    }
}

struct AddResourceButton: View {
    @ObservedObject var router: Router
    @State private var adding = false

    var body: some View {
        Button { adding = true } label: { Label("Add resource", systemImage: "plus") }
            .fixedSize()
            .help("Add a backend that this Mac will route requests to")
            .sheet(isPresented: $adding) { AddResourceFlow(router: router) }
    }
}

struct DevicePage: View {
    @ObservedObject var router: Router
    @State private var editing: Backend?
    @State private var sharing = false
    @State private var removing: Backend?
    var body: some View {
        if let config = router.config {
            Panel {
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 16) {
                        deviceIdentity(config)
                        Spacer(minLength: 6)
                        sharingButton
                    }
                    VStack(alignment: .leading, spacing: 12) {
                        deviceIdentity(config)
                        sharingButton
                    }
                }
            }
            if router.canPauseSharing { Panel { TeamSharingSwitch(router: router) } }
            Panel {
                Toggle("Private inference", isOn: Binding(
                    get: { router.privateInference },
                    set: { enabled in router.act { try await router.edit { $0.private_only = enabled } } }
                )).font(.headline).toggleStyle(.switch).disabled(router.busy)
                Text("Use only loopback or Tailscale connections to relays and inference backends. This excludes OpenAI, OpenRouter and other public endpoints. Cloudflare manages team access, and Tailscale may use a DERP relay.")
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            Panel { KeepAwakeControls(wake: router.wake) }
            SectionTitle(title: "Routed through this Mac", count: config.resources.count)
            Panel {
                if config.resources.isEmpty {
                    EmptyMessage(icon: "cpu", title: "No configured resources", message: "Connect a local server, OpenAI, OpenRouter or another OpenAI-compatible API.")
                } else {
                    ForEach(Array(config.resources.enumerated()), id: \.element.id) { index, backend in
                        if index > 0 { Divider().padding(.vertical, 8) }
                        VStack(alignment: .leading, spacing: 7) {
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                Image(systemName: backend.providerName != nil ? "cloud" : "cpu")
                                    .foregroundStyle(Ink.teal).accessibilityHidden(true)
                                Text(backend.name).font(.headline).lineLimit(2).help(backend.name)
                                Spacer(minLength: 0)
                                if let live = router.resources.first(where: { $0.id == backend.id }) {
                                    ResourcePauseButton(router: router, resource: live)
                                }
                                Button("Edit") { editing = backend }
                                    .accessibilityLabel("Edit " + backend.name)
                                Menu {
                                    Button("Remove resource", role: .destructive) { removing = backend }
                                } label: { Image(systemName: "ellipsis.circle") }
                                .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                                .accessibilityLabel("Options for " + backend.name)
                            }
                            let live = router.resources.first { $0.id == backend.id }
                            HStack {
                                ResourceModelsButton(models: backend.models, configured: true)
                                Spacer(minLength: 4)
                                if let live { ResourceStatus(resource: live) }
                            }
                            HStack(spacing: 8) {
                                Text(backend.providerName ?? backend.base_url).lineLimit(1).truncationMode(.middle).help(backend.base_url)
                                Text("·").accessibilityHidden(true)
                                Text(backend.concurrentLimit == 1 ? "1 concurrent request" : "\(backend.concurrentLimit) concurrent requests")
                            }.font(.caption).foregroundStyle(.secondary)
                            if backend.rpm > 0 {
                                Text("\(backend.rpm) requests per minute").font(.caption).foregroundStyle(.secondary)
                            }
                            if backend.kind == "openrouter" {
                                if let live, live.online, let used = live.key_used_usd, let limit = live.key_limit_usd {
                                    OpenRouterUsage(used: used, limit: limit)
                                } else {
                                    Text("Maximum allowed key limit \(backend.monthly_usd, format: .currency(code: "USD"))")
                                        .font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                                }
                            }
                            if let detail = live?.detail, !detail.isEmpty {
                                Label(detail, systemImage: "exclamationmark.circle")
                                    .font(.caption).foregroundStyle(Ink.warning)
                                    .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                            }
                            CheckConnectionButton(router: router, resourceID: backend.id, name: backend.name)
                        }
                    }
                }
            }
            .sheet(item: $editing) { BackendEditor(router: router, initial: $0) }
            .sheet(isPresented: $sharing) { SharingEditor(router: router, initial: config) }
            .confirmationDialog("Remove this resource?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), presenting: removing) { backend in
                Button("Remove " + backend.name, role: .destructive) {
                    router.act {
                        try await router.edit {
                            if let pool = $0.pools.first(where: { $0.members.contains(backend.id) }) {
                                throw LocalError.message("Remove this resource from the pool “\(pool.name)” first.")
                            }
                            $0.resources.removeAll { $0.id == backend.id }
                            $0.paused_resources?.removeAll { $0 == backend.id }
                        }
                    }
                }
            }
        }
    }
    private var sharingButton: some View {
        Button("Sharing settings…") { sharing = true }.fixedSize()
    }

    private func deviceIdentity(_ config: RouterConfig) -> some View {
        HStack(spacing: 12) {
            Image(systemName: "laptopcomputer").font(.title2)
                .foregroundStyle(Ink.teal).frame(width: 38, height: 38)
                .background(Ink.soft, in: RoundedRectangle(cornerRadius: 9))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(config.device_name).font(.headline).lineLimit(2).help(config.device_name)
                Text(config.contribute ? (router.sharingPaused ? "Team sharing is paused." : "Team sharing is enabled.") : "Only clients of this Mac’s router can use these resources.")
                    .font(.callout).foregroundStyle(.secondary)
            }
        }
    }

}

private struct AddResourceFlow: View {
    @ObservedObject var router: Router
    @State private var selection: Backend?
    @State private var catalog: BackendCatalog?
    @State private var endpoints = [LocalEndpoint]()
    @State private var scanning = true
    @State private var problem: String?
    @State private var revision = 0

    var body: some View {
        if let selection {
            BackendEditor(router: router, initial: selection, initialCatalog: catalog) {
                self.selection = nil
                catalog = nil
            }
        } else {
            ResourceCatalog(endpoints: endpoints, searching: scanning, problem: problem, refresh: { revision += 1 }) {
                var backend = $0
                if backend.kind == "openai_api", !router.managed {
                    backend.api_key_env = "OPENAI_API_KEY"
                }
                selection = backend
                catalog = $1
            }
            .task(id: revision) {
                scanning = true
                problem = nil
                do {
                    let result = try await router.discoverLocal()
                    guard !Task.isCancelled else { return }
                    endpoints = result
                } catch {
                    guard !Task.isCancelled else { return }
                    problem = "Couldn’t check local servers. You can still enter a URL below."
                }
                scanning = false
            }
        }
    }
}

private struct BackendEditor: View {
    @ObservedObject var router: Router
    @State private var backend: Backend
    @State private var key = ""
    @State private var catalog: BackendCatalog?
    @State private var catalogTarget: CatalogTarget?
    @State private var approvedTarget: CatalogTarget?
    @State private var refreshNumber = 0
    @State private var inProgress = false
    @State private var discoveryError: String?
    @State private var userEditedModels = false
    @State private var automaticModel: String?

    private var credential: String {
        backend.kind == "openai_api" ? key.trimmingCharacters(in: .whitespacesAndNewlines) : key
    }

    private var target: CatalogTarget {
        CatalogTarget(base_url: backend.base_url, api_key_env: backend.api_key_env, api_key: credential)
    }

    private struct Lookup: Equatable { let target: CatalogTarget; let refresh: Int }

    @MainActor private func loadCatalog(_ lookup: Lookup) async {
        let input = lookup.target
        if let previous = catalogTarget, previous != input {
            if previous.base_url != input.base_url, !userEditedModels, let automaticModel, backend.models == [automaticModel] {
                backend.setModels([])
                self.automaticModel = nil
            }
            catalog = nil
            catalogTarget = nil
        }
        if catalogTarget == input, catalog != nil, lookup.refresh == 0 { return }
        discoveryError = nil
        inProgress = false
        // Credentialed discovery runs only after the user confirms the exact target.
        guard (input.api_key_env.isEmpty && input.api_key.isEmpty) || approvedTarget == input else { return }
        guard let url = URL(string: input.base_url), ["http", "https"].contains(url.scheme), url.host != nil else { return }
        do {
            try await Task.sleep(for: .milliseconds(500))
            guard !Task.isCancelled, target == input else { return }
            inProgress = true
            let result = try await router.discoverModels(input)
            guard !Task.isCancelled, target == input else { return }
            catalog = result
            catalogTarget = input
            if result.models.count == 1, backend.models.isEmpty, !userEditedModels {
                backend.setModels(result.models)
                automaticModel = backend.model
            }
            inProgress = false
        } catch {
            guard !Task.isCancelled, target == input else { return }
            inProgress = false
            discoveryError = error.localizedDescription
        }
    }

    @ViewBuilder private var modelField: some View {
        Section("Models") {
            HStack {
                Button(inProgress ? "Finding models…" : "Find models") {
                    approvedTarget = target
                    refreshNumber += 1
                }.disabled(inProgress || backend.base_url.isEmpty)
                if inProgress { ProgressView().controlSize(.small) }
                if let catalog, catalogTarget == target {
                    Text("\(catalog.models.count) found").font(.caption).foregroundStyle(.secondary)
                }
            }
            if backend.kind == "openai_api" {
                Text("Choose chat or reasoning models. The catalog also lists models for other tasks.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            if let discoveryError { Text(discoveryError).font(.caption).foregroundStyle(Ink.warning) }
            ResourceModelSelector(selected: backend.models, catalog: catalogTarget == target ? catalog?.models : nil) { ids in
                userEditedModels = true
                automaticModel = nil
                backend.setModels(ids)
            }
        }
        .task(id: Lookup(target: target, refresh: refreshNumber)) {
            await loadCatalog(Lookup(target: target, refresh: refreshNumber))
        }
    }
    private let back: (() -> Void)?
    private let originalURL: String

    init(router: Router, initial: Backend, initialCatalog: BackendCatalog? = nil, back: (() -> Void)? = nil) {
        self.router = router
        self.back = back
        originalURL = initial.base_url
        _backend = State(initialValue: initial)
        if let initialCatalog {
            _catalog = State(initialValue: initialCatalog)
            _catalogTarget = State(initialValue: CatalogTarget(base_url: initial.base_url, api_key_env: "", api_key: ""))
            _automaticModel = State(initialValue: initial.models.first)
        }
        title = back == nil ? "Edit resource" : initial.name.isEmpty ? "Connect an endpoint" : "Connect " + initial.name
    }

    private let title: String
    private var valid: Bool {
        !backend.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
        !backend.models.isEmpty && backend.models.count <= Backend.modelLimit &&
        !backend.base_url.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
        (backend.providerName == nil || !backend.api_key_env.isEmpty) &&
        (key.isEmpty || (!credential.isEmpty && !backend.api_key_env.isEmpty)) &&
        (back == nil || !router.managed || backend.api_key_env != backend.keyAccount || !key.isEmpty)
    }

    @MainActor private func save() async throws {
        let restart = !key.isEmpty
        if restart {
            guard router.managed else { throw LocalError.message("Set the key in the environment of the router you started from Terminal.") }
            try await Secrets.put(credential, account: backend.api_key_env)
        }
        var saved = backend
        if saved.kind == "llama", saved.base_url != originalURL { saved.kind = "openai" }
        if catalogTarget == target, let catalog { saved.base_url = catalog.base_url }
        try await router.edit {
            if saved.providerName == nil, $0.resources.contains(where: { $0.id != saved.id && $0.base_url == saved.base_url }) {
                throw LocalError.message("This server is already configured. Edit it in This device to change the selected models.")
            }
            if let index = $0.resources.firstIndex(where: { $0.id == saved.id }) { $0.resources[index] = saved }
            else { $0.resources.append(saved) }
        }
        if restart { await router.restartManaged() }
    }

    var body: some View {
        SheetFrame(title: title, saveTitle: "Save resource", idealHeight: 625, valid: valid, save: save) {
            if let back {
                Button(action: back) { Label("Resource catalog", systemImage: "chevron.left") }
                    .buttonStyle(.borderless)
            }
            Section {
                TextField("Display name", text: $backend.name, prompt: Text("e.g. Desktop GPU"))
                if let provider = backend.providerName {
                    LabeledContent("Provider", value: provider)
                } else {
                    Field(title: "OpenAI-compatible API base URL") {
                        TextField("https://api.example.com/v1", text: $backend.base_url)
                            .textFieldStyle(.roundedBorder)
                            .onChange(of: backend.base_url) { _, _ in
                                if !backend.api_key_env.isEmpty || !key.isEmpty {
                                    backend.api_key_env = ""
                                    key = ""
                                    approvedTarget = nil
                                }
                            }
                    }
                }
            } header: { Text("Connection") } footer: {
                Text("Shared requests go through this Mac. It must stay online while your team uses this resource.")
            }
            Section("Credentials") {
                if backend.kind == "openai_api" {
                    Link("Create an OpenAI API key", destination: URL(string: "https://platform.openai.com/api-keys")!)
                    Text("OpenAI bills your API project for requests, including team usage when sharing is on.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if router.managed, backend.api_key_env.isEmpty {
                    Button("Add API key…") { backend.api_key_env = Backend().keyAccount }
                }
                if router.managed, !backend.api_key_env.isEmpty {
                    Field(title: "API key in Keychain") {
                        SecureField(back == nil ? "Leave blank to keep existing key" : "Paste a provider key", text: $key)
                            .textFieldStyle(.roundedBorder)
                    }
                    Text("Saving a new key restarts the router and interrupts active requests.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if router.managed {
                    DisclosureGroup("Environment variable") {
                        TextField("RELAYPOOL_BACKEND_…", text: $backend.api_key_env).textFieldStyle(.roundedBorder)
                    }
                } else {
                    TextField("API key environment variable", text: $backend.api_key_env)
                }
            }
            modelField
            Section("Request limits") {
                LabeledContent("Simultaneous requests") {
                    TextField("Concurrent requests", value: $backend.concurrentLimit, format: .number)
                        .labelsHidden().textFieldStyle(.roundedBorder).frame(width: 65)
                    Stepper("Concurrent requests", value: $backend.concurrentLimit, in: 1...1024).labelsHidden()
                }
                Text(backend.providerName != nil ? "Limits concurrent paid requests across local and team clients." : "Set the number of requests this server can handle at once. For paid APIs, set a spending cap with your provider.")
                    .font(.caption).foregroundStyle(.secondary)
                TextField("Requests per minute", value: $backend.rpm, format: .number)
                if backend.kind == "openai_api" {
                    Text("Set 0 for no local rate limit. Check spending in your OpenAI dashboard.")
                        .font(.caption).foregroundStyle(.secondary)
                    Link("View OpenAI usage", destination: URL(string: "https://platform.openai.com/usage")!)
                }
                if backend.kind == "openrouter" {
                    TextField("Maximum allowed key limit (USD)", value: $backend.monthly_usd, format: .number)
                    Text("Set a monthly or lifetime limit on your OpenRouter key. RelayPool checks that the limit is at or below this amount before each request. OpenRouter enforces spending and chooses the provider.")
                        .font(.callout).foregroundStyle(.secondary)
                }
            }
        }
    }
}

private struct SharingEditor: View {
    @ObservedObject var router: Router
    @State private var value: RouterConfig
    init(router: Router, initial: RouterConfig) { self.router = router; _value = State(initialValue: initial) }
    var body: some View {
        SheetFrame(title: "Device sharing", saveTitle: "Save settings", idealHeight: 405, valid: !value.device_name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty) {
            try await router.edit {
                $0.device_name = value.device_name
                $0.contribute = value.contribute
                $0.peer_listen = value.peer_listen
                $0.advertise_url = value.advertise_url
            }
        } fields: {
            Section("Device") {
                TextField("Device name", text: $value.device_name)
                Toggle("Share resources with my team", isOn: $value.contribute)
                    .toggleStyle(.switch)
                Text("Teammates reach these backends through this Mac’s router. They lose access when it goes offline.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            if value.contribute {
                Section("Team connection") {
                    Field(title: "Listen address") {
                        TextField("e.g. 100.64.0.10:11459", text: $value.peer_listen).textFieldStyle(.roundedBorder)
                    }
                    Field(title: "Address reachable by teammates") {
                        TextField("e.g. http://100.64.0.10:11459", text: $value.advertise_url).textFieldStyle(.roundedBorder)
                    }
                    Text("Use your Tailscale address or an HTTPS reverse proxy. Keep the local inference endpoint on loopback.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
        }
    }
}

struct PoolsPage: View {
    @ObservedObject var router: Router
    @State private var editor: Pool?
    @State private var deleting: Pool?
    var body: some View {
        HStack {
            Text("Use a pool name as the model in your client.").font(.callout).foregroundStyle(.secondary)
            Spacer()
            Button { editor = Pool(name: "", members: []) } label: { Label("New pool", systemImage: "plus") }
        }
        Panel {
            HStack {
                Image(systemName: "shuffle").foregroundStyle(Ink.teal)
                Text("auto").font(.system(.headline, design: .monospaced))
                Spacer()
                Text("Built-in").font(.caption).foregroundStyle(.secondary)
            }
            Text("Routes to eligible resources automatically.").foregroundStyle(.secondary).font(.callout).padding(.top, 3)
        }
        ForEach(router.config?.pools ?? []) { pool in
            Panel {
                VStack(alignment: .leading, spacing: 9) {
                    HStack {
                        Text(pool.name).font(.system(.headline, design: .monospaced)).lineLimit(2).help(pool.name)
                        Spacer()
                        Button("Edit") { editor = pool }.accessibilityLabel("Edit " + pool.name)
                        Menu { Button("Delete pool", role: .destructive) { deleting = pool } } label: { Image(systemName: "ellipsis.circle") }
                            .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize().accessibilityLabel("Options for " + pool.name)
                    }
                    Text(pool.strategy == "least_busy" ? "Least busy first" : "Ordered failover").font(.caption).foregroundStyle(.secondary)
                    ForEach(Array(pool.members.enumerated()), id: \.element) { index, member in
                        let resource = router.resources.first { $0.id == member }
                        HStack {
                            Text("\(index + 1)").font(.caption.monospacedDigit()).frame(width: 18)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(resource?.name ?? member).lineLimit(2).help(resource?.name ?? member)
                                if let device = resource?.device_name, !device.isEmpty {
                                    Text("via \(device)").font(.caption).foregroundStyle(.secondary).lineLimit(1)
                                }
                            }
                            Spacer(minLength: 4)
                            ResourceStatus(resource: resource)
                            if let resource { ResourcePauseButton(router: router, resource: resource) }
                        }.font(.callout).accessibilityElement(children: .contain)
                    }
                }
            }
        }
        Color.clear.frame(height: 0)
            .sheet(item: $editor) { PoolEditor(router: router, initial: $0) }
            .confirmationDialog("Delete this routing pool?", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), presenting: deleting) { pool in
                Button("Delete " + pool.name, role: .destructive) { router.act { try await router.edit { $0.pools.removeAll { $0.name == pool.name } } } }
            }
    }
}

private struct PoolEditor: View {
    @ObservedObject var router: Router
    let original: String
    @State private var name: String
    @State private var members: [String]
    @State private var strategy: String
    init(router: Router, initial: Pool) {
        self.router = router; original = initial.name
        _name = State(initialValue: initial.name)
        _members = State(initialValue: initial.members)
        _strategy = State(initialValue: initial.strategy ?? "ordered")
    }
    var body: some View {
        SheetFrame(title: original.isEmpty ? "New routing pool" : "Edit routing pool", saveTitle: "Save pool",
                   valid: !name.isEmpty && !members.isEmpty && name.lowercased() != "auto") {
            try await router.edit {
                if original != name && $0.pools.contains(where: { $0.name == name }) { throw LocalError.message("A pool already uses this name.") }
                let value = Pool(name: name, members: members, strategy: strategy)
                if let index = $0.pools.firstIndex(where: { $0.name == original }) { $0.pools[index] = value } else { $0.pools.append(value) }
            }
        } fields: {
            Section("Routing") {
                TextField("Pool name", text: $name, prompt: Text("e.g. daily-driver"))
                if name.lowercased() == "auto" {
                    Text("The built-in pool uses this name.").font(.caption).foregroundStyle(Ink.warning)
                }
                Picker("Strategy", selection: $strategy) {
                    Text("Ordered failover").tag("ordered")
                    Text("Least busy first").tag("least_busy")
                }
                Text(strategy == "ordered" ? "Uses the first available member. When its slots are full, the next request goes to the next available member." : "Prefers a member with spare capacity and a lighter workload. Busy members are skipped.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Members (\(members.count))") {
                if members.isEmpty { Text("Choose a resource below.").font(.callout).foregroundStyle(.secondary) }
                ForEach(Array(members.enumerated()), id: \.element) { index, id in
                    let memberName = router.resources.first { $0.id == id }?.name ?? id
                    HStack(spacing: 8) {
                        Text("\(index + 1)").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                            .frame(minWidth: 16)
                        Text(memberName).lineLimit(2).help(memberName)
                        Spacer(minLength: 0)
                        Button { if index > 0 { members.swapAt(index - 1, index) } } label: { Image(systemName: "chevron.up") }
                            .disabled(index == 0).help("Move up").accessibilityLabel("Move \(memberName) up")
                        Button { if index < members.count - 1 { members.swapAt(index, index + 1) } } label: { Image(systemName: "chevron.down") }
                            .disabled(index == members.count - 1).help("Move down").accessibilityLabel("Move \(memberName) down")
                        Button { members.removeAll { $0 == id } } label: { Image(systemName: "minus.circle") }
                            .help("Remove from pool").accessibilityLabel("Remove \(memberName) from pool")
                    }.buttonStyle(.borderless)
                }
            }
            Section("Available resources") {
                let options = router.resources.filter { !members.contains($0.id) }
                if options.isEmpty { Text("No additional resources available.").font(.callout).foregroundStyle(.secondary) }
                ForEach(options) { item in
                    Button { members.append(item.id) } label: {
                        HStack {
                            Text(item.name).lineLimit(2).help(item.name)
                            Spacer()
                            Image(systemName: "plus.circle")
                        }.contentShape(Rectangle())
                    }.buttonStyle(.borderless).accessibilityLabel("Add \(item.name) to pool")
                }
            }
        }
    }
}

struct TeamPage: View {
    @ObservedObject var router: Router
    @State private var controlURL = ""
    @State private var code = ""
    @State private var confirmJoin = false

    private var address: String { controlURL.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var inviteCode: String { code.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        if let issue = router.status?.cloud_error, !issue.isEmpty {
            Label(issue, systemImage: "icloud.slash").font(.callout).foregroundStyle(Ink.warning)
                .textSelection(.enabled)
        }
        if router.status?.enrolled == true {
            Panel {
                HStack(spacing: 12) {
                    Image(systemName: "person.2.fill").font(.title2).foregroundStyle(Ink.teal)
                        .frame(width: 40, height: 40).background(Ink.soft, in: RoundedRectangle(cornerRadius: 10))
                        .accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: 4) {
                        let name = router.status?.team?.name ?? ""
                        Text(name.isEmpty ? "Your team" : name).font(.headline).lineLimit(2).help(name)
                        Text("Signed in on this device").font(.callout).foregroundStyle(.secondary)
                    }
                }
                if let url = router.config?.control_url, !url.isEmpty {
                    Divider().padding(.vertical, 4)
                    LabeledContent("Control plane") {
                        Text(url).font(.system(.caption, design: .monospaced))
                            .lineLimit(2).truncationMode(.middle).help(url).textSelection(.enabled)
                    }.font(.callout)
                }
            }
            if router.canPauseSharing { Panel { TeamSharingSwitch(router: router) } }
            let resources = router.teamResources
            if !resources.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        SectionTitle(title: "Team resources")
                        Spacer()
                        Text("\(resources.filter(\.online).count) of \(resources.count) online")
                            .font(.callout.monospacedDigit()).foregroundStyle(.secondary)
                    }
                    Panel { ResourceInventory(router: router, resources: resources) }
                }
            }
            Panel {
                Toggle("Share request metrics with team", isOn: Binding(
                    get: { router.config?.share_analytics ?? false },
                    set: { enabled in router.act { try await router.edit { $0.share_analytics = enabled } } }
                )).font(.headline).toggleStyle(.switch).disabled(router.busy)
                Text("Share model, pool and resource names, outcomes, attempt timings, and reported usage for new requests. Prompts and responses stay out of reports.")
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            SectionTitle(title: "Invitations")
            Panel {
                HStack(alignment: .firstTextBaseline) {
                    Text("Invite a teammate").font(.headline)
                    Spacer()
                    Button("Create invite") { router.act { try await router.makeInvite() } }
                        .disabled(router.busy).fixedSize()
                }
                if let invite = router.invite {
                    codeRow(invite)
                }
                Divider().padding(.vertical, 8)
                Text("Join another team").font(.headline)
                HStack {
                    TextField("Invite code", text: $code).textFieldStyle(.roundedBorder)
                        .onSubmit { if !inviteCode.isEmpty && !router.busy { confirmJoin = true } }
                    Button("Join team…") { confirmJoin = true }
                        .disabled(inviteCode.isEmpty || router.busy).fixedSize()
                }
            }
            .confirmationDialog("Switch teams for your account?", isPresented: $confirmJoin) {
                Button("Join invited team") {
                    let next = inviteCode
                    router.act { try await router.join(next); code = "" }
                }
            } message: { Text("All devices enrolled under your account will use the new team.") }
            if let stats = router.status?.stats {
                SectionTitle(title: "Across RelayPool")
                Panel {
                    HStack(spacing: 24) {
                        Label(stats.devices == 1 ? "1 device online" : "\(stats.devices) devices online", systemImage: "desktopcomputer")
                        Label(stats.resources == 1 ? "1 resource online" : "\(stats.resources) resources online", systemImage: "cpu")
                    }.font(.callout.weight(.medium))
                }
            }
        } else {
            Panel {
                VStack(alignment: .leading, spacing: 12) {
                    Text("Connect this device").font(.headline).accessibilityAddTraits(.isHeader)
                    Field(title: "Control plane URL") {
                        TextField("https://your-worker.workers.dev", text: $controlURL)
                            .textFieldStyle(.roundedBorder)
                            .onSubmit(startEnrollment)
                    }
                    Button(router.enrollment == nil ? "Start device enrollment" : "Request a new code", action: startEnrollment)
                        .disabled(router.busy || address.isEmpty)
                    if let enroll = router.enrollment {
                        Divider()
                        Text("Device approval code").font(.callout.weight(.semibold))
                        codeRow(enroll.user_code)
                        if let url = URL(string: enroll.verification_uri), ["https", "http"].contains(url.scheme?.lowercased() ?? "") {
                            Link(destination: url) { Label("Open approval page", systemImage: "arrow.up.right.square") }
                        }
                    } else {
                        Text("Approve this device in your browser after requesting a code.")
                            .font(.callout).foregroundStyle(.secondary)
                    }
                }
            }
            .onChange(of: router.config?.control_url, initial: true) { old, new in
                if controlURL.isEmpty || controlURL == old { controlURL = new ?? "" }
            }
        }
    }

    private func startEnrollment() {
        let url = address
        guard !url.isEmpty, !router.busy else { return }
        router.act {
            try await router.edit { $0.control_url = url }
            try await router.beginEnrollment()
        }
    }

    private func codeRow(_ value: String) -> some View {
        HStack(spacing: 8) {
            Text(value).font(.system(.body, design: .monospaced)).textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 4)
            CopyCodeButton(code: value).id(value)
        }.padding(9).background(Ink.canvas, in: RoundedRectangle(cornerRadius: 6))
    }
}

private struct CopyCodeButton: View {
    let code: String
    @State private var copied = false

    var body: some View {
        Button {
            copyText(code)
            copied = true
        } label: {
            Label(copied ? "Copied" : "Copy code", systemImage: copied ? "checkmark" : "doc.on.doc")
        }.controlSize(.small).fixedSize()
        .task(id: copied) {
            guard copied else { return }
            do { try await Task.sleep(for: .seconds(2)); copied = false } catch {}
        }
    }
}
