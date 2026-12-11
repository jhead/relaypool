import SwiftUI

private struct SheetFrame<Fields: View>: View {
    let title: String
    let saveTitle: String
    let valid: Bool
    let save: () async throws -> Void
    @ViewBuilder var fields: Fields
    @State private var saving = false
    @State private var error: String?
    @Environment(\.dismiss) private var dismiss
    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(title).font(.title2.weight(.semibold)).padding(20)
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 15) { fields }
                    .frame(maxWidth: .infinity, alignment: .leading).padding(20)
            }
            if let error {
                Text(error).font(.callout).foregroundStyle(Ink.warning).padding(.horizontal, 20).padding(.bottom, 8)
            }
            Divider()
            HStack {
                if saving { ProgressView().controlSize(.small) }
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction).disabled(saving)
                Button(saveTitle) {
                    saving = true
                    Task {
                        do { try await save(); dismiss() }
                        catch { self.error = error.localizedDescription }
                        saving = false
                    }
                }.keyboardShortcut(.defaultAction).disabled(!valid || saving)
            }.padding(15)
        }.frame(width: 490, height: 515).tint(Ink.teal).interactiveDismissDisabled(saving)
    }
}

private struct Field<Control: View>: View {
    let title: String
    @ViewBuilder var control: Control
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(title).font(.callout.weight(.semibold))
            control
        }
    }
}

struct AddResourceButton: View {
    @ObservedObject var router: Router
    @State private var draft: Backend?

    var body: some View {
        Button { draft = Backend() } label: { Label("Add resource", systemImage: "plus") }
            .fixedSize()
            .help("Configure an inference resource on this Mac")
            .sheet(item: $draft) { BackendEditor(router: router, initial: $0) }
    }
}

struct DevicePage: View {
    @ObservedObject var router: Router
    @State private var editing: Backend?
    @State private var sharing = false
    @State private var removing: Backend?
    var body: some View {
        Panel { KeepAwakeControls(wake: router.wake) }
        if let config = router.config {
            Panel {
                HStack {
                    VStack(alignment: .leading, spacing: 5) {
                        Label(config.device_name, systemImage: "laptopcomputer").font(.headline)
                        Text(config.contribute ? "Sharing configured resources with your team" : "Resources on this device are private")
                            .font(.callout).foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Sharing settings") { sharing = true }
                }
            }
            SectionTitle(title: "Configured resources", count: config.resources.count)
            Panel {
                if config.resources.isEmpty {
                    EmptyMessage(icon: "cpu", title: "Add an inference backend", message: "Connect a running llama.cpp server or a capped OpenRouter key.")
                } else {
                    ForEach(Array(config.resources.enumerated()), id: \.element.id) { index, backend in
                        if index > 0 { Divider().padding(.vertical, 8) }
                        HStack {
                            VStack(alignment: .leading, spacing: 5) {
                                Text(backend.name).font(.headline)
                                ResourceModelsButton(models: backend.models, configured: true)
                                let live = router.resources.first { $0.id == backend.id }
                                Text("Concurrent requests: \(backend.concurrentLimit)").font(.caption).foregroundStyle(.secondary)
                                if backend.kind == "openrouter" {
                                    Text("\(backend.rpm) requests per minute").font(.caption).foregroundStyle(.secondary)
                                    SpendReservation(reserved: live?.reserved_usd, ceiling: backend.monthly_usd)
                                }
                                if let detail = live?.detail, !detail.isEmpty {
                                    Text(detail).font(.caption).foregroundStyle(Ink.warning)
                                        .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                                }
                            }
                            Spacer()
                            Button("Edit") { editing = backend }
                            Menu {
                                Button("Remove resource", role: .destructive) { removing = backend }
                            } label: { Image(systemName: "ellipsis") }
                            .menuStyle(.borderlessButton).fixedSize().accessibilityLabel("Resource options")
                        }
                    }
                }
            }
            Text("GPU inference runs in your llama.cpp server. RelayPool routes requests to its OpenAI-compatible endpoint.")
                .font(.callout).foregroundStyle(.secondary)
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
                            }
                        }
                    }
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

    private var target: CatalogTarget {
        CatalogTarget(base_url: backend.base_url, api_key_env: backend.api_key_env, api_key: key)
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
        Field(title: "Models") {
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
    init(router: Router, initial: Backend) { self.router = router; _backend = State(initialValue: initial) }
    var body: some View {
        SheetFrame(title: "Inference resource", saveTitle: "Save resource",
                   valid: !backend.name.isEmpty && !backend.models.isEmpty && backend.models.count <= Backend.modelLimit && !backend.base_url.isEmpty) {
            let restart = !key.isEmpty
            if restart {
                guard router.managed else { throw LocalError.message("Set the key in the environment of the router you started from Terminal.") }
                try Secrets.put(key, account: backend.api_key_env)
            }
            var saved = backend
            if catalogTarget == target, let catalog { saved.base_url = catalog.base_url }
            try await router.edit {
                if let index = $0.resources.firstIndex(where: { $0.id == saved.id }) { $0.resources[index] = saved }
                else { $0.resources.append(saved) }
            }
            if restart { await router.restartManaged() }
        } fields: {
            Picker("Provider", selection: $backend.kind) {
                Text("llama.cpp").tag("llama"); Text("OpenRouter").tag("openrouter")
            }.pickerStyle(.segmented)
            .onChange(of: backend.kind) { _, value in
                backend.setModels([])
                automaticModel = nil
                userEditedModels = false
                if value == "openrouter" {
                    backend.base_url = "https://openrouter.ai/api/v1"
                    backend.max_concurrent = 4
                    backend.rpm = 10
                    backend.monthly_usd = 5
                    if backend.api_key_env.isEmpty { backend.api_key_env = "RELAYPOOL_BACKEND_" + backend.id.replacingOccurrences(of: "-", with: "").uppercased() }
                } else {
                    backend.base_url = "http://127.0.0.1:8080/v1"
                    backend.max_concurrent = 1
                    backend.monthly_usd = 0
                    backend.rpm = 0
                    backend.api_key_env = ""
                    key = ""
                }
            }
            Field(title: "Display name") { TextField("e.g. MacBook Pro", text: $backend.name) }
            Field(title: "Backend URL") { TextField("http://127.0.0.1:8080/v1", text: $backend.base_url) }
            modelField
            Field(title: "API key environment variable") { TextField("Optional for llama.cpp", text: $backend.api_key_env) }
            if router.managed, !backend.api_key_env.isEmpty {
                Field(title: "Save a backend key in Keychain") { SecureField("Leave blank to keep existing key", text: $key) }
                Text("Saving a key restarts this app’s router and interrupts active requests. Keychain variables must begin with RELAYPOOL_BACKEND_.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Field(title: "Simultaneous request limit") {
                HStack {
                    TextField("Concurrent requests", value: $backend.concurrentLimit, format: .number).frame(width: 65)
                    Stepper("Concurrent requests", value: $backend.concurrentLimit, in: 1...1024).labelsHidden()
                }
                Text(backend.kind == "llama" ? "Match your llama.cpp server’s parallel slots. Other requests spill over to eligible pool members." : "Limits concurrent paid requests across local and team clients.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Field(title: "Requests per minute") {
                TextField("Requests per minute", value: $backend.rpm, format: .number).frame(maxWidth: 120)
            }
            if backend.kind == "openrouter" {
                Field(title: "Local spending ceiling (USD)") {
                    TextField("Monthly ceiling", value: $backend.monthly_usd, format: .number).frame(maxWidth: 120)
                }
                Text("Create a dedicated OpenRouter key with a monthly or non-resetting credit limit at or below this ceiling.")
                    .font(.callout).foregroundStyle(.secondary)
                Text("Each request reserves the provider’s full input context plus the requested output limit. Holds persist through failure or cancellation and remain in the ledger for the request’s UTC date and the next 32 UTC dates. A cheaper model can fit a smaller ceiling.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }
}

private struct SharingEditor: View {
    @ObservedObject var router: Router
    @State private var value: RouterConfig
    init(router: Router, initial: RouterConfig) { self.router = router; _value = State(initialValue: initial) }
    var body: some View {
        SheetFrame(title: "Device sharing", saveTitle: "Save settings", valid: !value.device_name.isEmpty) {
            try await router.edit {
                $0.device_name = value.device_name
                $0.contribute = value.contribute
                $0.peer_listen = value.peer_listen
                $0.advertise_url = value.advertise_url
            }
        } fields: {
            Field(title: "Device name") { TextField("Device name", text: $value.device_name) }
            Toggle("Contribute resources to my team", isOn: $value.contribute)
            Text("Team devices connect directly to the sharing address. Keep the local inference endpoint on loopback.")
                .font(.callout).foregroundStyle(.secondary)
            if value.contribute {
                Field(title: "Listen address") { TextField("e.g. 100.64.0.10:11459", text: $value.peer_listen) }
                Field(title: "Address reachable by teammates") { TextField("e.g. http://100.64.0.10:11459", text: $value.advertise_url) }
                Text("Use your Tailscale address or an HTTPS reverse proxy.").font(.caption).foregroundStyle(.secondary)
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
                        Text(pool.name).font(.system(.headline, design: .monospaced))
                        Spacer()
                        Button("Edit") { editor = pool }
                        Menu { Button("Delete pool", role: .destructive) { deleting = pool } } label: { Image(systemName: "ellipsis") }
                            .menuStyle(.borderlessButton).fixedSize().accessibilityLabel("Pool options")
                    }
                    Text(pool.strategy == "least_busy" ? "Least busy first" : "Ordered failover").font(.caption).foregroundStyle(.secondary)
                    ForEach(Array(pool.members.enumerated()), id: \.element) { index, member in
                        let resource = router.resources.first { $0.id == member }
                        HStack {
                            Text("\(index + 1)").font(.caption.monospacedDigit()).frame(width: 18)
                            StatusDot(color: resource?.online == true ? Ink.teal : .secondary)
                            Text(resource?.name ?? member).lineLimit(1)
                        }.font(.callout)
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
            Field(title: "Pool name") { TextField("e.g. daily-driver", text: $name) }
            Picker("Routing strategy", selection: $strategy) {
                Text("Ordered failover").tag("ordered")
                Text("Least busy first").tag("least_busy")
            }
            Text(strategy == "ordered" ? "Uses the first available member. When its slots are full, the next request goes to the next available member." : "Prefers a member with spare capacity and a lighter workload. Busy members are skipped.")
                .font(.callout).foregroundStyle(.secondary)
            Field(title: "Members") {
                if members.isEmpty { Text("Select resources below to build this pool.").font(.callout).foregroundStyle(.secondary) }
                ForEach(Array(members.enumerated()), id: \.element) { index, id in
                    HStack {
                        Text("\(index + 1)").monospacedDigit().foregroundStyle(.secondary)
                        Text(router.resources.first { $0.id == id }?.name ?? id).lineLimit(1)
                        Spacer()
                        Button { if index > 0 { members.swapAt(index - 1, index) } } label: { Image(systemName: "arrow.up") }
                            .disabled(index == 0).accessibilityLabel("Move up")
                        Button { if index < members.count - 1 { members.swapAt(index, index + 1) } } label: { Image(systemName: "arrow.down") }
                            .disabled(index == members.count - 1).accessibilityLabel("Move down")
                        Button { members.removeAll { $0 == id } } label: { Image(systemName: "minus") }.accessibilityLabel("Remove member")
                    }.padding(.vertical, 3)
                }
            }
            Divider()
            Field(title: "Available resources") {
                let options = router.resources.filter { !members.contains($0.id) }
                if options.isEmpty { Text("No additional resources available.").font(.callout).foregroundStyle(.secondary) }
                ForEach(options) { item in
                    Button { members.append(item.id) } label: { Label(item.name, systemImage: "plus.circle") }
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
    var body: some View {
        if let issue = router.status?.cloud_error, !issue.isEmpty {
            Label(issue, systemImage: "icloud.slash").font(.callout).foregroundStyle(Ink.warning)
        }
        Panel {
            if router.status?.enrolled == true {
                VStack(alignment: .leading, spacing: 7) {
                    Label(router.status?.team?.name.nonempty ?? "Your team", systemImage: "person.2").font(.headline)
                    Text("Signed in on this device").font(.callout).foregroundStyle(.secondary)
                    if let url = router.config?.control_url { Text(url).textSelection(.enabled).font(.caption).foregroundStyle(.secondary) }
                }
            } else {
                VStack(alignment: .leading, spacing: 10) {
                    Text("Connect this device").font(.headline)
                    Text("Enter your RelayPool control plane URL, then approve the device in your browser.")
                        .font(.callout).foregroundStyle(.secondary)
                    TextField("https://your-worker.workers.dev", text: $controlURL)
                    Button("Start device enrollment") {
                        let address = controlURL.trimmingCharacters(in: .whitespacesAndNewlines)
                        router.act { try await router.edit { $0.control_url = address }; try await router.beginEnrollment() }
                    }.disabled(router.busy || controlURL.isEmpty)
                    if let enroll = router.enrollment {
                        Divider()
                        Text("Device code").font(.caption).foregroundStyle(.secondary)
                        HStack {
                            Text(enroll.user_code).font(.system(.title3, design: .monospaced)).textSelection(.enabled)
                            Button("Copy code") { copyText(enroll.user_code) }
                            if let url = URL(string: enroll.verification_uri), ["https", "http"].contains(url.scheme?.lowercased() ?? "") {
                                Link("Open approval page", destination: url)
                            }
                        }
                    }
                }
            }
        }.onAppear { controlURL = router.config?.control_url ?? "" }
        if router.status?.enrolled == true {
            Panel {
                Toggle("Share request metrics with team", isOn: Binding(
                    get: { router.config?.share_analytics ?? false },
                    set: { enabled in router.act { try await router.edit { $0.share_analytics = enabled } } }
                )).toggleStyle(.switch).disabled(router.busy)
                Text("Share model, pool and resource names, outcomes, attempt timings, and reported usage for new requests. Prompts and responses stay out of reports.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            SectionTitle(title: "Invitations")
            Panel {
                VStack(alignment: .leading, spacing: 12) {
                    HStack {
                        Text("Invite someone to this team").font(.headline)
                        Spacer()
                        Button("Create invite") { router.act { try await router.makeInvite() } }.disabled(router.busy)
                    }
                    if let invite = router.invite {
                        HStack {
                            Text(invite).font(.system(.callout, design: .monospaced)).textSelection(.enabled)
                            Spacer()
                            Button("Copy code") { copyText(invite) }
                        }
                    }
                    Divider()
                    Text("Join another team").font(.headline)
                    HStack {
                        TextField("Invite code", text: $code)
                        Button("Join team…") { confirmJoin = true }.disabled(code.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || router.busy)
                    }
                }
            }.confirmationDialog("Switch teams for your account?", isPresented: $confirmJoin) {
                Button("Join invited team") {
                    let next = code.trimmingCharacters(in: .whitespacesAndNewlines)
                    router.act { try await router.join(next); code = "" }
                }
            } message: { Text("All devices enrolled under your account will use the new team.") }
        }
        if router.status?.enrolled == true, let stats = router.status?.stats {
            SectionTitle(title: "Across RelayPool")
            Panel {
                HStack(spacing: 30) {
                    Label("\(stats.devices) devices", systemImage: "desktopcomputer")
                    Label("\(stats.resources) resources", systemImage: "cpu")
                }.font(.callout.weight(.medium))
            }
        }
    }
}

private extension String {
    var nonempty: String? { isEmpty ? nil : self }
}
