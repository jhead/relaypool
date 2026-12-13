import SwiftUI

struct PauseAllButton: View {
    @ObservedObject var router: Router

    var body: some View {
        let paused = router.status?.paused == true
        Button {
            router.act { try await router.pause(!paused) }
        } label: {
            Label(paused ? "Resume all" : "Pause all", systemImage: paused ? "play.fill" : "pause.fill")
        }
        .controlSize(.small)
        .disabled(router.busy || router.status == nil)
        .help(paused ? "Resume routing on this Mac. Individual pauses stay in effect."
                     : "Stop new local and team requests on this Mac. Active requests will finish.")
    }
}

struct ResourcePauseButton: View {
    @ObservedObject var router: Router
    let resource: InventoryResource

    var body: some View {
        if resource.paused != nil {
            let paused = resource.isPaused
            let action = (paused ? "Resume " : "Pause ") + resource.name
            Button {
                router.act { try await router.pauseResource(resource.id, paused: !paused) }
            } label: {
                Image(systemName: paused ? "play.circle.fill" : "pause.circle")
                    .font(.system(size: 17, weight: .medium))
                    .foregroundStyle(paused ? Ink.teal : Color.secondary)
                    .frame(width: 26, height: 26)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(router.busy)
            .accessibilityLabel(action)
            .help(action + (resource.local ? " for local and team requests" : " on this Mac only"))
        }
    }
}

struct TeamSharingSwitch: View {
    @ObservedObject var router: Router
    var compact = false

    var body: some View {
        if router.canPauseSharing {
            let allPaused = router.status?.paused == true
            HStack {
                Toggle(isOn: Binding(
                    get: { !router.sharingPaused },
                    set: { enabled in router.act { try await router.pauseSharing(!enabled) } }
                )) {
                    VStack(alignment: .leading, spacing: 3) {
                        Text("Share with team").font(compact ? .body : .headline)
                        if !compact {
                            Text(allPaused ? "All routing is paused on this Mac." :
                                 router.sharingPaused ? "Only this Mac can use its resources. Active requests can finish." :
                                 "Teammates can send requests to this Mac’s enabled resources.")
                                .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .toggleStyle(.switch).controlSize(compact ? .small : .regular)
                .disabled(router.busy || allPaused)
                .help(allPaused ? "Resume all to change team sharing." : "Control incoming team requests without affecting your own routing.")
            }
        }
    }
}

struct TrayResources: View {
    @ObservedObject var router: Router

    var body: some View {
        if !router.resources.isEmpty {
            let height = CGFloat(min(router.resources.count, 3)) * 42
            ScrollView {
                LazyVStack(spacing: 0) {
                    ForEach(router.resources) { resource in
                        HStack(spacing: 8) {
                            Image(systemName: resource.symbol)
                                .foregroundStyle(resource.online ? Ink.teal : Color.secondary)
                                .frame(width: 20)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(resource.name).font(.callout.weight(.medium)).lineLimit(1)
                                Text(resource.local ? "This Mac" : resource.device_name)
                                    .font(.caption).lineLimit(1).foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 2)
                            ResourceStatus(resource: resource)
                            ResourcePauseButton(router: router, resource: resource)
                        }.frame(height: 42)
                    }
                }
            }.frame(height: height).scrollBounceBehavior(.basedOnSize)
        }
    }
}
