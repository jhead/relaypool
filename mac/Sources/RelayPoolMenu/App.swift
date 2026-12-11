import AppKit
import SwiftUI

@main
struct RelayPoolMenu: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) var delegate
    var body: some Scene {
        MenuBarExtra {
            Tray(router: delegate.router, open: delegate.open)
        } label: {
            TrayLabel(router: delegate.router)
        }.menuBarExtraStyle(.window)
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
    private var dashboard: NSWindow?
    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        router.wake.start()
        router.start()
        show(.overview, activate: false)
    }
    func applicationWillTerminate(_ notification: Notification) { router.wake.stop(); router.stop() }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        open(router.page)
        return true
    }
    func open(_ page: Page) { show(page, activate: true) }

    private func show(_ page: Page, activate: Bool) {
        router.page = page
        if dashboard == nil {
            let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 960, height: 660),
                                  styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
            window.title = "RelayPool"
            window.titleVisibility = .hidden
            window.titlebarAppearsTransparent = true
            window.isReleasedWhenClosed = false
            window.minSize = NSSize(width: 780, height: 540)
            window.contentView = NSHostingView(rootView: Dashboard(router: router))
            window.center()
            window.setFrameAutosaveName("RelayPoolDashboard")
            dashboard = window
        }
        if activate { NSApp.activate(ignoringOtherApps: true) }
        if dashboard?.isMiniaturized == true { dashboard?.deminiaturize(nil) }
        dashboard?.makeKeyAndOrderFront(nil)
    }
}

struct Tray: View {
    @ObservedObject var router: Router
    let open: (Page) -> Void
    @State private var copied = false
    var body: some View {
        VStack(alignment: .leading, spacing: 13) {
            HStack {
                BrandMark(size: 30)
                Text("RelayPool").font(.system(size: 18, weight: .semibold))
                Spacer()
                StatusDot(color: router.status == nil ? .secondary : router.status?.paused == true ? Ink.warning : Ink.teal)
                Text(router.stateText).foregroundStyle(.secondary).font(.callout)
            }
            Divider()
            if let status = router.status {
                HStack {
                    Label("\(router.online.count) online", systemImage: "cpu")
                    Spacer()
                    Label("\(router.workloads.filter { $0.status == "active" || $0.status == "running" }.count) active", systemImage: "waveform.path.ecg")
                }.font(.callout)
                HStack {
                    Text(router.endpoint).font(.system(.caption, design: .monospaced)).lineLimit(1)
                    Spacer()
                    Button { copyText(router.endpoint); copied = true } label: {
                        Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    }.buttonStyle(.plain).help("Copy endpoint").accessibilityLabel("Copy endpoint")
                }.padding(10).background(Ink.canvas, in: RoundedRectangle(cornerRadius: 7))
                Button { router.act { try await router.pause(!status.paused) } } label: {
                    Label(status.paused ? "Resume routing" : "Pause routing", systemImage: status.paused ? "play" : "pause")
                }.disabled(router.busy)
            } else {
                Text(router.connection).font(.callout).foregroundStyle(.secondary)
            }
            Divider()
            KeepAwakeControls(wake: router.wake, compact: true)
            Divider()
            HStack {
                Button("Open dashboard") { open(.overview) }.keyboardShortcut(.defaultAction)
                Spacer()
                Menu {
                    Button("Analytics") { open(.analytics) }
                    Button("Routing pools") { open(.pools) }
                    Button("This device") { open(.resources) }
                    Button("Team") { open(.team) }
                    Divider()
                    Button("Quit RelayPool") { NSApp.terminate(nil) }.keyboardShortcut("q")
                } label: { Image(systemName: "ellipsis.circle") }
                .menuStyle(.borderlessButton).fixedSize().accessibilityLabel("More options")
            }
            if let message = router.notice {
                Button(message) { open(.overview) }.buttonStyle(.plain).foregroundStyle(Ink.warning).font(.caption).lineLimit(3)
            }
        }.padding(17).frame(width: 315).onDisappear { copied = false }
    }
}
