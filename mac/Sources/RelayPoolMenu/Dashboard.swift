import SwiftUI

struct Dashboard: View {
    @ObservedObject var router: Router

    var body: some View {
        NavigationSplitView {
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    BrandMark(size: 32)
                    VStack(alignment: .leading, spacing: 2) {
                        Text("RelayPool").font(.title3.weight(.semibold))
                        if let team = router.status?.team?.name, !team.isEmpty {
                            Text(team).font(.caption).foregroundStyle(.secondary).lineLimit(1).help(team)
                        }
                    }
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 16).padding(.vertical, 16)

                List(selection: Binding<Page?>(get: { router.page }, set: { if let page = $0 { router.page = page } })) {
                    Section("Workspace") {
                        sidebarItem(.overview)
                        sidebarItem(.analytics)
                        sidebarItem(.pools)
                    }
                    Section("Settings") {
                        sidebarItem(.resources)
                        sidebarItem(.team)
                    }
                }.listStyle(.sidebar)

                Divider().padding(.horizontal, 13)
                HStack(spacing: 9) {
                    Image(systemName: "desktopcomputer").foregroundStyle(.secondary).accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: 3) {
                        Text(router.config?.device_name.nilIfEmpty ?? "Local router").font(.callout.weight(.medium)).lineLimit(1)
                        HStack(spacing: 5) {
                            if router.isConnecting {
                                ProgressView().controlSize(.mini)
                            } else {
                                StatusDot(color: router.status == nil ? .secondary : router.status?.paused == true ? Ink.warning : Ink.teal)
                            }
                            Text(router.stateText).font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    Spacer(minLength: 0)
                }.padding(15).accessibilityElement(children: .combine)
            }
            .navigationSplitViewColumnWidth(min: 156, ideal: 190, max: 260)
        } detail: {
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 16) {
                        if let message = router.notice {
                            HStack(alignment: .firstTextBaseline, spacing: 9) {
                                Image(systemName: "exclamationmark.circle.fill").foregroundStyle(Ink.warning).accessibilityHidden(true)
                                Text(message).font(.callout).textSelection(.enabled)
                                Spacer(minLength: 0)
                                Button { router.notice = nil } label: { Image(systemName: "xmark") }
                                    .buttonStyle(.borderless).accessibilityLabel("Dismiss message").help("Dismiss message")
                            }.padding(12).background(Ink.warning.opacity(0.10), in: RoundedRectangle(cornerRadius: 9))
                        }
                        if router.status == nil {
                            Panel {
                                if router.isConnecting {
                                    HStack(spacing: 10) {
                                        ProgressView().controlSize(.small)
                                        Text(router.connection).font(.callout)
                                    }.padding(.vertical, 3).accessibilityElement(children: .combine)
                                } else {
                                    EmptyMessage(icon: "cable.connector", title: "Local router disconnected", message: router.connection)
                                    Button("Start local router") { router.startHelper() }.padding(.leading, 52)
                                }
                            }
                        } else {
                            switch router.page {
                            case .overview: Overview(router: router, scrollTo: { proxy.scrollTo($0, anchor: .top) })
                            case .analytics: AnalyticsPage(router: router).id(router.status?.team?.id ?? "")
                            case .pools: PoolsPage(router: router)
                            case .resources: DevicePage(router: router)
                            case .team: TeamPage(router: router)
                            }
                        }
                    }
                    .frame(maxWidth: 980, alignment: .leading)
                    .padding(22)
                    .frame(maxWidth: .infinity)
                }
                .id(router.page)
            }
            .background(Ink.canvas)
            .navigationTitle(router.page.rawValue)
            .toolbar {
                if router.config != nil && [.overview, .team, .resources].contains(router.page) {
                    ToolbarItem(placement: .primaryAction) { AddResourceButton(router: router) }
                }
            }
        }
        .navigationSplitViewStyle(.balanced)
        .tint(Ink.teal)
    }

    private func sidebarItem(_ page: Page) -> some View {
        Label(page.rawValue, systemImage: page.symbol).tag(page)
    }
}

private extension String {
    var nilIfEmpty: String? { isEmpty ? nil : self }
}

enum OverviewSection: Hashable {
    case resources, workloads
}

private struct EndpointCard: View {
    @ObservedObject var router: Router
    let scrollTo: (OverviewSection) -> Void
    @State private var copied = false
    private var paused: Bool { router.status?.paused == true }
    private var activeCount: Int { router.workloads.filter { ["active", "running"].contains($0.status) }.count }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    Label("Local inference endpoint", systemImage: "terminal")
                        .font(.headline)
                    Spacer()
                    Button {
                        let next = !paused
                        router.act { try await router.pause(next) }
                    } label: {
                        Label(paused ? "Resume" : "Pause", systemImage: paused ? "play.fill" : "pause.fill")
                    }
                    .controlSize(.small).disabled(router.busy)
                    .help(paused ? "Resume routing requests" : "Pause routing requests")
                }
                HStack(spacing: 10) {
                    Text(router.endpoint)
                        .font(.system(size: 20, weight: .medium, design: .monospaced))
                        .textSelection(.enabled).lineLimit(2).truncationMode(.middle)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Button {
                        copyText(router.endpoint)
                        copied = true
                    } label: {
                        Image(systemName: copied ? "checkmark" : "doc.on.doc")
                            .frame(width: 22, height: 22)
                    }
                    .buttonStyle(.borderless)
                    .accessibilityLabel(copied ? "Endpoint copied" : "Copy endpoint")
                    .help(copied ? "Copied" : "Copy endpoint")
                    .task(id: copied) {
                        guard copied else { return }
                        try? await Task.sleep(for: .seconds(1.6))
                        if !Task.isCancelled { copied = false }
                    }
                    .onDisappear { copied = false }
                }
                .padding(.vertical, 6).padding(.horizontal, 11)
                .background(Ink.card, in: RoundedRectangle(cornerRadius: 7))
                .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(Ink.line, lineWidth: 0.8))
            }
            .padding(17)
            .background(LinearGradient(colors: [Ink.endpointTint, Ink.soft.opacity(0.40)], startPoint: .topLeading, endPoint: .bottomTrailing))
            Divider()
            HStack(spacing: 0) {
                shortcut(value: "\(router.online.count)/\(router.resources.count)", title: "Resources online") { scrollTo(.resources) }
                Divider().padding(.vertical, 12)
                shortcut(value: "\(activeCount)", title: "Active workloads") { scrollTo(.workloads) }
                Divider().padding(.vertical, 12)
                shortcut(value: router.config.map { String($0.pools.count) } ?? "—", title: "Routing pools") { router.page = .pools }
            }
            .fixedSize(horizontal: false, vertical: true)
        }
        .panelSurface()
    }

    private func shortcut(value: String, title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 3) {
                HStack {
                    Text(value).font(.system(.title2, design: .rounded, weight: .semibold)).monospacedDigit()
                    Spacer(minLength: 4)
                    Image(systemName: "chevron.right").font(.caption2.weight(.semibold)).foregroundStyle(.tertiary)
                }
                Text(title).font(.caption).foregroundStyle(.secondary)
            }
            .padding(.horizontal, 15).padding(.vertical, 11)
            .contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityLabel(title).accessibilityValue(value)
    }
}

struct Overview: View {
    @ObservedObject var router: Router
    let scrollTo: (OverviewSection) -> Void

    var body: some View {
        EndpointCard(router: router, scrollTo: scrollTo)
        if let issue = router.status?.cloud_error, !issue.isEmpty {
            Label(issue, systemImage: "icloud.slash").font(.callout).foregroundStyle(Ink.warning).textSelection(.enabled)
        }
        VStack(alignment: .leading, spacing: 8) {
            SectionTitle(title: "Resources", count: router.resources.count)
            Panel {
                if router.resources.isEmpty {
                    EmptyMessage(icon: "cpu", title: "No resources connected", message: router.status?.enrolled == true
                                 ? "Add a llama.cpp server or OpenRouter account on this Mac. Resources shared by teammates will also appear here."
                                 : "Add a llama.cpp server or OpenRouter account on this Mac, or connect to a team with shared resources.")
                    if router.status?.enrolled != true {
                        Button("Connect to team") { router.page = .team }
                            .padding(.leading, 52).padding(.top, 3)
                    }
                } else {
                    ForEach(Array(router.resources.enumerated()), id: \.element.id) { index, resource in
                        if index > 0 { Divider().padding(.vertical, 4) }
                        HStack(spacing: 12) {
                            Image(systemName: resource.symbol).font(.title3)
                                .foregroundStyle(Ink.teal).frame(width: 36, height: 36)
                                .background(Ink.soft, in: RoundedRectangle(cornerRadius: 9))
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: 4) {
                                Text(resource.name).font(.headline)
                                HStack(spacing: 5) {
                                    ResourceModelsButton(models: resource.availableModels, configured: false)
                                    if !resource.availableModels.isEmpty && !resource.device_name.isEmpty {
                                        Text("·").accessibilityHidden(true)
                                    }
                                    if !resource.device_name.isEmpty {
                                        Text("via \(resource.device_name)").lineLimit(1)
                                            .help("Requests reach this backend through \(resource.device_name).")
                                    }
                                }.foregroundStyle(.secondary).font(.caption)
                                if resource.kind == "openrouter", resource.local || resource.reserved_usd != nil {
                                    SpendReservation(reserved: resource.reserved_usd,
                                                     ceiling: router.config?.resources.first { $0.id == resource.id }?.monthly_usd)
                                }
                                if let detail = resource.detail, !detail.isEmpty {
                                    Text(detail).font(.caption).foregroundStyle(Ink.warning)
                                        .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                                }
                            }
                            Spacer(minLength: 3)
                            VStack(alignment: .trailing, spacing: 5) {
                                HStack(spacing: 5) {
                                    StatusDot(color: resource.online ? (resource.full ? Ink.warning : Ink.teal) : .secondary)
                                    Text(resource.availability).font(.callout)
                                }
                                Capacity(resource: resource)
                            }.fixedSize(horizontal: true, vertical: false)
                        }
                    }
                }
            }
        }.id(OverviewSection.resources)
        VStack(alignment: .leading, spacing: 8) {
            SectionTitle(title: "Workloads")
            Panel {
                if router.workloads.isEmpty {
                    EmptyMessage(icon: "waveform.path.ecg", title: "No workloads yet", message: "Requests sent to your local endpoint appear here.")
                } else {
                    ForEach(Array(router.workloads.enumerated()), id: \.element.id) { index, item in
                        if index > 0 { Divider().padding(.vertical, 3) }
                        HStack {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(item.pool).font(.headline)
                                Text(router.resources.first { $0.id == item.resource }?.name ?? item.resource)
                                    .font(.caption).foregroundStyle(.secondary)
                            }
                            Spacer()
                            Text(item.status.capitalized).font(.callout)
                            if let date = (try? Date(item.started_at, strategy: .iso8601)) ?? (try? Date(item.started_at, strategy: .iso8601.time(includingFractionalSeconds: true))) {
                                Text(date, style: .time).font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                                    .help(date.formatted(date: .abbreviated, time: .standard))
                            }
                        }.accessibilityElement(children: .combine)
                    }
                }
            }
        }.id(OverviewSection.workloads)
    }
}
