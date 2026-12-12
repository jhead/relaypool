import AppKit
import SwiftUI

@main
struct RelayPoolMenu: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @Environment(\.openWindow) private var openWindow

    var body: some Scene {
        Window("RelayPool", id: "dashboard") {
            Dashboard(router: delegate.router)
                .frame(minWidth: 780, minHeight: 540)
        }
        .defaultSize(width: 1040, height: 720)
        .windowResizability(.contentMinSize)
        .commands {
            SidebarCommands()
            CommandGroup(after: .sidebar) {
                Divider()
                ForEach(Array(Page.allCases.enumerated()), id: \.element) { index, page in
                    Button(page.rawValue) { show(page) }
                        .keyboardShortcut(KeyEquivalent(Character(String(index + 1))), modifiers: .command)
                }
            }
        }

        MenuBarExtra {
            Tray(router: delegate.router, open: show)
        } label: {
            TrayLabel(router: delegate.router)
        }
        .menuBarExtraStyle(.window)
    }

    private func show(_ page: Page) {
        delegate.router.page = page
        openWindow(id: "dashboard")
        NSApp.activate()
    }
}

private struct TrayLabel: View {
    @ObservedObject var router: Router
    var body: some View {
        Image(systemName: router.status == nil ? "network.slash" : router.status?.paused == true ? "pause.circle" : "point.3.connected.trianglepath.dotted")
            .accessibilityLabel("RelayPool, " + router.stateText)
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let router = Router()

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        router.wake.start()
        router.start()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    func applicationWillTerminate(_ notification: Notification) {
        router.wake.stop()
        router.stop()
    }
}

struct Tray: View {
    @ObservedObject var router: Router
    let open: (Page) -> Void
    @State private var copyFeedback: UUID?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                BrandMark(size: 31)
                VStack(alignment: .leading, spacing: 2) {
                    Text("RelayPool").font(.headline)
                    HStack(spacing: 5) {
                        StatusDot(color: router.status == nil ? .secondary : router.status?.paused == true ? Ink.warning : Ink.teal)
                        Text(router.stateText).foregroundStyle(.secondary).font(.caption)
                    }
                }
                Spacer()
                if let status = router.status {
                    Button {
                        router.act { try await router.pause(!status.paused) }
                    } label: {
                        Label(status.paused ? "Resume" : "Pause", systemImage: status.paused ? "play.fill" : "pause.fill")
                    }
                    .controlSize(.small)
                    .disabled(router.busy)
                    .help(status.paused ? "Resume routing new requests" : "Pause routing new requests")
                }
            }
            .padding(.bottom, 12)

            if router.status != nil {
                Button {
                    copyText(router.endpoint)
                    copyFeedback = UUID()
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "terminal").foregroundStyle(.secondary)
                        Text(router.endpoint)
                            .font(.system(.callout, design: .monospaced))
                            .lineLimit(1).truncationMode(.middle)
                        Spacer(minLength: 0)
                        Image(systemName: copyFeedback == nil ? "doc.on.doc" : "checkmark")
                            .foregroundStyle(Ink.teal)
                    }
                    .padding(9)
                    .background(.quaternary.opacity(0.6), in: RoundedRectangle(cornerRadius: 7))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("Copy local inference endpoint")
                .accessibilityLabel(copyFeedback == nil ? "Copy local inference endpoint" : "Endpoint copied")
                .accessibilityValue(router.endpoint)
                .task(id: copyFeedback) {
                    guard copyFeedback != nil else { return }
                    do { try await Task.sleep(for: .seconds(2)); copyFeedback = nil } catch {}
                }

                HStack {
                    Label("\(router.online.count) of \(router.resources.count) online", systemImage: "cpu")
                    Spacer()
                    let active = router.workloads.filter { ["active", "running"].contains($0.status) }.count
                    Label("\(active) active", systemImage: "waveform.path.ecg")
                }
                .font(.callout.monospacedDigit()).foregroundStyle(.secondary)
                .padding(.vertical, 10)
            } else {
                Text(router.connection).font(.callout).foregroundStyle(.secondary).padding(.bottom, 10)
            }
            Divider()
            KeepAwakeControls(wake: router.wake, compact: true).padding(.vertical, 12)
            if let message = router.notice {
                Button { open(.overview) } label: {
                    Label(message, systemImage: "exclamationmark.circle")
                        .multilineTextAlignment(.leading).lineLimit(3)
                }
                .buttonStyle(.plain).foregroundStyle(Ink.warning).font(.caption).padding(.bottom, 10)
            }
            Divider()
            HStack {
                Button { open(.overview) } label: { Label("Open Dashboard", systemImage: "macwindow") }
                    .keyboardShortcut(.defaultAction)
                Spacer()
                Menu {
                    ForEach(Page.allCases.filter { $0 != .overview }) { page in
                        Button { open(page) } label: { Label(page.rawValue, systemImage: page.symbol) }
                    }
                    Divider()
                    Button("Quit RelayPool") { NSApp.terminate(nil) }.keyboardShortcut("q")
                } label: { Image(systemName: "ellipsis.circle") }
                .menuStyle(.borderlessButton).fixedSize().accessibilityLabel("More options")
            }
            .padding(.top, 12)
        }
        .padding(14)
        .frame(width: 320)
        .onDisappear { copyFeedback = nil }
    }
}
