import XCTest
import SwiftUI
@testable import RelayPoolMenu

final class ModelSelectionTests: XCTestCase {
    @MainActor
    func testLocalCatalogAndProviderDefaults() throws {
        let presets = [
            LocalEndpoint(engine: "ollama", name: "Ollama", base_url: "http://127.0.0.1:11434/v1", configured: false, detected: true, models: ["model"]),
            LocalEndpoint(engine: "lmstudio", name: "LM Studio", base_url: "http://127.0.0.1:1234/v1", configured: false, detected: false, models: []),
            LocalEndpoint(engine: "llama.cpp", name: "llama.cpp", base_url: "http://127.0.0.1:8080/v1", configured: true, detected: true, models: ["a", "b"])
        ]
        XCTAssertEqual(presets[0].draft.models, ["model"])
        XCTAssertEqual(presets[0].draft.base_url, presets[0].base_url)
        XCTAssertEqual(presets[0].draft.kind, "openai")
        XCTAssertEqual(presets[0].draft.concurrentLimit, 1)
        XCTAssertTrue(presets[2].draft.models.isEmpty)
        let paid = Backend.openRouter()
        XCTAssertEqual(paid.api_key_env, paid.keyAccount)
        XCTAssertNotEqual(paid.keyAccount, Backend.openRouter().keyAccount)
        XCTAssertEqual(paid.concurrentLimit, 4)
        XCTAssertTrue(Backend().api_key_env.isEmpty)
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_CATALOG"] {
            _ = NSApplication.shared
            let rect = CGRect(x: 0, y: 0, width: 510, height: 625)
            let content = ResourceCatalog(endpoints: presets, searching: false, problem: nil, refresh: {}) { _, _ in }
            let host = NSHostingView(rootView: content)
            host.frame = rect
            let window = NSWindow(contentRect: rect, styleMask: [.borderless], backing: .buffered, defer: false)
            window.contentView = host
            host.layoutSubtreeIfNeeded()
            let bitmap = try XCTUnwrap(host.bitmapImageRepForCachingDisplay(in: rect))
            host.cacheDisplay(in: rect, to: bitmap)
            try XCTUnwrap(bitmap.representation(using: .png, properties: [:])).write(to: URL(fileURLWithPath: path))
        }
    }

    func testLegacySelectionAndResourceRoundTrip() throws {
        let legacy = Data(#"{"id":"gpu","name":"Local GPU","kind":"llama","base_url":"http://127.0.0.1:8080/v1","model":"old","max_concurrent":2,"rpm":5}"#.utf8)
        var backend = try JSONDecoder().decode(Backend.self, from: legacy)
        XCTAssertEqual(backend.models, ["old"])
        let legacyOutput = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(backend)) as? [String: Any])
        XCTAssertEqual(legacyOutput["models"] as? [String], ["old"])
        backend.setModels(["new", "old", "new"])
        let data = try JSONEncoder().encode(backend)
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(json["model"] as? String, "new")
        XCTAssertEqual(json["models"] as? [String], ["new", "old"])
        let reopened = try JSONDecoder().decode(Backend.self, from: data)
        XCTAssertEqual(reopened, backend)
        XCTAssertEqual(reopened.concurrentLimit, 2)
        XCTAssertEqual(reopened.rpm, 5)
    }

    func testRescanningAndBulkSelectionPreserveOfflineIDsAndDefault() {
        let selected = ["private-model", "existing"]
        let refreshed = ModelChoices(selected: selected, catalog: ["existing", "new", "new-extra", "new"], search: "NEW")
        XCTAssertEqual(refreshed.ids, ["existing", "new", "new-extra", "private-model"])
        XCTAssertEqual(refreshed.matches, ["new", "new-extra"])
        XCTAssertEqual(refreshed.selectedWithMatches, ["private-model", "existing", "new", "new-extra"])
        let offline = ModelChoices(selected: selected, catalog: [], search: "")
        XCTAssertEqual(offline.matches, selected)
    }

    @MainActor
    func testStatusSeparatesConfiguredAndHealthyModels() throws {
        let legacy = Data(#"{"id":"r","name":"Desktop","kind":"llama","model":"old","device_name":"WSL","local":false,"online":true}"#.utf8)
        var inventory = try JSONDecoder().decode(InventoryResource.self, from: legacy)
        XCTAssertEqual(inventory.availableModels, ["old"])
        inventory.models = ["old", "small"]
        XCTAssertEqual(inventory.availableModels, ["old", "small"])
        inventory.models = []
        XCTAssertTrue(inventory.availableModels.isEmpty)
        inventory.online = false
        inventory.models = nil
        XCTAssertTrue(inventory.availableModels.isEmpty)
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_MODEL_SELECTOR"] {
            _ = NSApplication.shared
            let rect = CGRect(x: 0, y: 0, width: 470, height: 325)
            let content = VStack(alignment: .leading, spacing: 8) {
                Text("Models").font(.headline)
                ResourceModelSelector(selected: ["qwen/qwen3-32b", "previously-configured"],
                                      catalog: ["qwen/qwen3-32b", "llama-instruct", "local-coder"]) { _ in }
                Spacer()
            }.padding().frame(width: rect.width, height: rect.height).background(Ink.card)
            let host = NSHostingView(rootView: content)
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
