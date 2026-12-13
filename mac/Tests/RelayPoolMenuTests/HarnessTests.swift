import XCTest
import SwiftUI
@testable import RelayPoolMenu

final class HarnessTests: XCTestCase {
    @MainActor
    func testPreviewAndReversibleSetup() async throws {
        guard let path = ProcessInfo.processInfo.environment["RELAYPOOL_TEST_HELPER"] else {
            throw XCTSkip("Set RELAYPOOL_TEST_HELPER to test the packaged CLI.")
        }
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let config = root.appendingPathComponent(".codex/config.toml")
        try FileManager.default.createDirectory(at: config.deletingLastPathComponent(), withIntermediateDirectories: true)
        let original = Data("# leave default alone\n".utf8)
        try original.write(to: config)
        let binary = URL(fileURLWithPath: path)
        let env = ["HOME": root.path, "RELAYPOOL_LISTEN": "127.0.0.1:11458"]
        func call(_ args: [String]) async throws -> Data {
            try await Harness.run(args, binary: binary, environment: env)
        }
        func list() async throws -> [Harness] {
            try JSONDecoder().decode([Harness].self, from: await call(["list"]))
        }
        let initial = try await list()
        XCTAssertEqual(initial.map(\.id), ["codex", "claude", "opencode", "hermes"])
        XCTAssertEqual(initial.map(\.state), ["ready", "missing", "missing", "missing"])
        let codex = initial[0]
        XCTAssertTrue(codex.snippet.contains("wire_api = \"responses\""))
        _ = try await call(["add", "codex", "--revision", codex.revision])
        let installed = try await list()
        XCTAssertEqual(installed[0].state, "installed")
        XCTAssertEqual(try Data(contentsOf: config), original)
        _ = try await call(["remove", "codex", "--revision", installed[0].revision])
        XCTAssertFalse(FileManager.default.fileExists(atPath: codex.path))
        XCTAssertEqual(try Data(contentsOf: config), original)
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_HARNESSES"] {
            _ = NSApplication.shared
            let choices = HarnessChoices(items: installed) { _ in }
            let host = NSHostingView(rootView: choices.padding().frame(width: 800).background(Ink.canvas))
            let rect = CGRect(origin: .zero, size: host.fittingSize)
            host.frame = rect
            let window = NSWindow(contentRect: rect, styleMask: [.borderless], backing: .buffered, defer: false)
            window.contentView = host
            host.layoutSubtreeIfNeeded()
            let bitmap = try XCTUnwrap(host.bitmapImageRepForCachingDisplay(in: rect))
            host.cacheDisplay(in: rect, to: bitmap)
            try XCTUnwrap(bitmap.representation(using: .png, properties: [:])).write(to: URL(fileURLWithPath: path))
        }
    }
}
