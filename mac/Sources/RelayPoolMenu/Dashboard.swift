import SwiftUI

struct Dashboard: View {
    @ObservedObject var router: Router
    var body: some View {
        HStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 5) {
                HStack(spacing: 9) {
                    BrandMark()
                    Text("RelayPool").font(.system(size: 19, weight: .semibold))
                }.padding(.bottom, 29).padding(.leading, 8)
                ForEach(Page.allCases) { page in
                    Button { router.page = page } label: {
                        HStack(spacing: 10) {
                            Image(systemName: page.symbol).frame(width: 19)
                            Text(page.rawValue).fontWeight(router.page == page ? .semibold : .regular).fixedSize(horizontal: true, vertical: false)
                            Spacer()
                        }.padding(.horizontal, 11).padding(.vertical, 10)
                            .background(router.page == page ? Ink.soft : .clear, in: RoundedRectangle(cornerRadius: 8))
                            .contentShape(Rectangle())
                    }.buttonStyle(.plain).foregroundStyle(router.page == page ? Ink.teal : .primary)
                    .accessibilityAddTraits(router.page == page ? [.isSelected] : [])
                }
                Spacer()
                Divider().padding(.bottom, 6)
                HStack {
                    StatusDot(color: router.status == nil ? .secondary : router.status?.paused == true ? Ink.warning : Ink.teal)
                    Text(router.stateText).font(.callout)
                }.padding(.leading, 10)
                Text(router.config?.device_name ?? "Local router").lineLimit(1)
                    .font(.caption).foregroundStyle(.secondary).padding(.leading, 25)
            }.padding(.horizontal, 14).padding(.top, 15).padding(.bottom, 19).frame(width: 180).background(Ink.card)
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    HStack(alignment: .firstTextBaseline) {
                        Text(router.page.rawValue).font(.system(size: 31, weight: .semibold)).tracking(-1.2)
                            .accessibilityAddTraits(.isHeader)
                        Spacer()
                        if let name = router.status?.team?.name, !name.isEmpty {
                            Label(name, systemImage: "person.2").font(.callout).foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                        if router.config != nil && [.overview, .team, .resources].contains(router.page) {
                            AddResourceButton(router: router)
                        }
                    }
                    if let message = router.notice {
                        HStack(alignment: .top) {
                            Image(systemName: "exclamationmark.circle")
                            Text(message).font(.callout).textSelection(.enabled)
                            Spacer()
                            Button { router.notice = nil } label: { Image(systemName: "xmark") }
                                .buttonStyle(.plain).accessibilityLabel("Dismiss message")
                        }.padding(12).background(Ink.warning.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
                    }
                    if router.status == nil {
                        Panel {
                            EmptyMessage(icon: "cable.connector", title: "Local router disconnected", message: router.connection)
                            Button("Start local router") { router.startHelper() }.padding(.top, 6)
                        }
                    } else {
                        switch router.page {
                        case .overview: Overview(router: router)
                        case .analytics: AnalyticsPage(router: router).id(router.status?.team?.id ?? "")
                        case .pools: PoolsPage(router: router)
                        case .resources: DevicePage(router: router)
                        case .team: TeamPage(router: router)
                        }
                    }
                }.frame(maxWidth: 1000, alignment: .leading).padding(26).frame(maxWidth: .infinity)
            }.frame(maxWidth: .infinity, maxHeight: .infinity).background(Ink.canvas)
        }.tint(Ink.teal)
    }
}

private struct EndpointCard: View {
    @ObservedObject var router: Router
    @State private var copied = false
    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Label("Local inference endpoint", systemImage: "terminal")
                    .font(.callout.weight(.semibold)).foregroundStyle(Color.white.opacity(0.82))
                Spacer()
                Button {
                    let paused = router.status?.paused == true
                    router.act { try await router.pause(!paused) }
                } label: {
                    Label(router.status?.paused == true ? "Resume" : "Pause", systemImage: router.status?.paused == true ? "play.fill" : "pause.fill")
                        .font(.caption.weight(.semibold)).padding(.vertical, 5).padding(.horizontal, 9)
                        .background(.white.opacity(0.12), in: Capsule())
                }.buttonStyle(.plain).disabled(router.busy)
            }
            HStack(alignment: .bottom, spacing: 18) {
                VStack(alignment: .leading, spacing: 12) {
                    Text(router.endpoint).font(.system(size: 19, weight: .medium, design: .monospaced))
                        .textSelection(.enabled).lineLimit(1).minimumScaleFactor(0.7)
                    Button {
                        copyText(router.endpoint)
                        copied = true
                    } label: { Label(copied ? "Copied" : "Copy endpoint", systemImage: copied ? "checkmark" : "doc.on.doc").font(.callout) }
                        .buttonStyle(.plain).foregroundStyle(Color(red: 0.69, green: 0.94, blue: 0.77))
                        .task(id: copied) { if copied { try? await Task.sleep(for: .seconds(1.6)); copied = false } }
                }
                Spacer()
                if !router.resources.isEmpty {
                    VStack(alignment: .trailing, spacing: 5) {
                        HStack(spacing: 3) {
                            ForEach(router.resources.prefix(20)) { resource in
                                Capsule().fill(resource.online ? Color(red: 0.64, green: 0.91, blue: 0.73) : .white.opacity(0.18))
                                    .frame(width: 3, height: 14)
                            }
                        }.accessibilityHidden(true)
                        Text("\(router.online.count) of \(router.resources.count) online")
                            .font(.caption.monospacedDigit()).foregroundStyle(.white.opacity(0.84))
                    }
                }
            }
        }.padding(20).foregroundStyle(.white)
            .background(LinearGradient(colors: [Color(red: 0.08, green: 0.20, blue: 0.18), Color(red: 0.14, green: 0.33, blue: 0.27)], startPoint: .leading, endPoint: .trailing), in: RoundedRectangle(cornerRadius: 14))
    }
}

struct Overview: View {
    @ObservedObject var router: Router
    var body: some View {
        EndpointCard(router: router)
        if let issue = router.status?.cloud_error, !issue.isEmpty {
            Label(issue, systemImage: "icloud.slash").font(.callout).foregroundStyle(Ink.warning)
        }
        SectionTitle(title: "Team resources", count: router.resources.count)
        Panel {
            if router.resources.isEmpty {
                EmptyMessage(icon: "cpu", title: "No resources connected", message: "Add a llama.cpp server or OpenRouter account on this Mac. Resources shared by teammates also appear here.")
                if router.status?.enrolled != true {
                    Button("Connect to team") { router.page = .team }
                        .padding(.top, 7)
                }
            } else {
                ForEach(Array(router.resources.enumerated()), id: \.element.id) { index, resource in
                    if index > 0 { Divider().padding(.vertical, 7) }
                    HStack(spacing: 12) {
                        Image(systemName: resource.symbol).font(.system(size: 20)).foregroundStyle(Ink.teal)
                            .frame(width: 41, height: 41).background(Ink.soft, in: RoundedRectangle(cornerRadius: 9))
                        VStack(alignment: .leading, spacing: 4) {
                            Text(resource.name).font(.headline)
                            HStack(spacing: 5) {
                                ResourceModelsButton(models: resource.availableModels, configured: false)
                                if !resource.availableModels.isEmpty && !resource.device_name.isEmpty {
                                    Text("·").accessibilityHidden(true)
                                }
                                Text(resource.device_name).lineLimit(1)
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
                        Spacer()
                        VStack(alignment: .trailing, spacing: 5) {
                            HStack(spacing: 5) {
                                StatusDot(color: resource.online ? (resource.full ? Ink.warning : Ink.teal) : .secondary)
                                Text(resource.availability).font(.callout).foregroundStyle(.secondary)
                            }
                            Capacity(resource: resource)
                        }.fixedSize(horizontal: true, vertical: false)
                    }
                }
            }
        }
        SectionTitle(title: "Workloads")
        Panel {
            if router.workloads.isEmpty {
                EmptyMessage(icon: "waveform.path.ecg", title: "No workloads yet", message: "Requests sent to your local endpoint appear here.")
            } else {
                ForEach(Array(router.workloads.enumerated()), id: \.element.id) { index, item in
                    if index > 0 { Divider().padding(.vertical, 5) }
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
                        }
                    }
                }
            }
        }
    }
}
