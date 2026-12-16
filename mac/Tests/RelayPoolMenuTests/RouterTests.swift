import XCTest
import SwiftUI
@testable import RelayPoolMenu

final class FixtureProtocol: URLProtocol {
    static var handler: ((URLRequest) throws -> Data)?
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        do {
            let data = try Self.handler!(request)
            client?.urlProtocol(self, didReceive: HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: nil)!, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch { client?.urlProtocol(self, didFailWithError: error) }
    }
    override func stopLoading() {}

    static func jsonBody(_ request: URLRequest) throws -> [String: Any] {
        var body = request.httpBody ?? Data()
        if let stream = request.httpBodyStream {
            stream.open()
            defer { stream.close() }
            var buffer = [UInt8](repeating: 0, count: 1024)
            while true {
                let count = stream.read(&buffer, maxLength: buffer.count)
                if count <= 0 { break }
                body.append(buffer, count: count)
            }
        }
        return try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
    }
}

final class RouterTests: XCTestCase {
    func testOpenAIPreset() throws {
        var provider = Backend.openAI()
        XCTAssertEqual(provider.providerName, "OpenAI")
        XCTAssertEqual(provider.api_key_env, provider.keyAccount)
        XCTAssertNotEqual(provider.api_key_env, Backend.openAI().api_key_env)
        XCTAssertEqual(provider.base_url, "https://api.openai.com/v1")
        XCTAssertEqual(provider.concurrentLimit, 4)
        XCTAssertEqual(provider.monthly_usd, 0)
        provider.setModels(["gpt-5", "gpt-5-mini"])
        let decoded = try JSONDecoder().decode(Backend.self, from: JSONEncoder().encode(provider))
        XCTAssertEqual(decoded, provider)
        XCTAssertEqual(decoded.kind, "openai_api")
        XCTAssertNil(Backend().providerName)
        XCTAssertEqual(Backend.openRouter().providerName, "OpenRouter")
    }

    private let statusJSON = """
    {"paused":false,"enrolled":true,"endpoint":"http://127.0.0.1:11458/v1","team":{"id":"fixture","name":"Preview team"},"stats":{"devices":7,"resources":12},"workloads":[{"id":"w","pool":"daily","resource":"gpu","started_at":"2026-12-11T10:00:00Z","status":"completed"}],"resources":[{"id":"gpu","name":"Studio desktop","kind":"llama","model":"qwen-instruct","online":true,"device_name":"RTX 4070 SUPER","local":false,"max_concurrent":2,"in_flight":2},{"id":"mac","name":"MacBook Pro","kind":"llama","model":"local-assistant","online":false,"device_name":"M4 Max","local":true,"detail":"Model server is offline"},{"id":"cloud","name":"OpenRouter","kind":"openrouter","model":"capped-fallback","online":true,"device_name":"MacBook Pro","local":true,"key_used_usd":0.598,"key_limit_usd":10,"max_concurrent":4,"in_flight":1},{"id":"asleep","name":"OpenRouter fallback","kind":"openrouter","model":"personal-model","models":["personal-model"],"online":false,"device_name":"Office Mac mini","local":false,"max_concurrent":4,"in_flight":4,"detail":"All slots occupied"}]}
    """
    private let configJSON = """
    {"control_url":"https://example.test","device_name":"MacBook Pro","contribute":false,"peer_listen":"127.0.0.1:11459","advertise_url":"","resources":null,"pools":[{"name":"daily","members":["gpu","mac","asleep"]}],"extension_field":9}
    """

    @MainActor
    func testPackagedHelper() async throws {
        guard let binary = ProcessInfo.processInfo.environment["RELAYPOOL_TEST_HELPER"] else {
            throw XCTSkip("Set RELAYPOOL_TEST_HELPER to test a packaged agent in an isolated state directory.")
        }
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let listen = "127.0.0.1:" + String(Int.random(in: 49152...64999))
        let process = Process()
        process.executableURL = URL(fileURLWithPath: binary)
        process.arguments = ["serve"]
        process.environment = ["RELAYPOOL_HOME": home.path, "RELAYPOOL_LISTEN": listen]
        try process.run()
        defer {
            if process.isRunning { process.terminate(); process.waitUntilExit() }
            try? FileManager.default.removeItem(at: home)
        }
        let router = Router(homeOverride: home, listenOverride: listen)
        for _ in 0..<35 {
            await router.refresh()
            if router.status != nil || !process.isRunning { break }
            try await Task.sleep(for: .milliseconds(100))
        }
        XCTAssertTrue(process.isRunning)
        let status = try XCTUnwrap(router.status)
        XCTAssertFalse(status.enrolled)
        XCTAssertFalse(status.paused)
        XCTAssertEqual(status.endpoint, "http://" + listen + "/v1")
        XCTAssertFalse(try XCTUnwrap(router.config).contribute)
        let presets = try await router.discoverLocal()
        XCTAssertEqual(presets.map(\.engine), ["ollama", "lmstudio", "llama.cpp"])
        var pauseFixture = Backend()
        pauseFixture.name = "Pause fixture"
        pauseFixture.base_url = "http://127.0.0.1:1/v1"
        pauseFixture.setModels(["chat"])
        try await router.edit { $0.resources = [pauseFixture] }
        try await router.pauseResource(pauseFixture.id, paused: true)
        try await router.pauseSharing(true)
        try await router.pause(true)
        try await router.edit { $0.device_name = "Isolated Mac integration test" }
        await router.refresh()
        XCTAssertEqual(router.config?.paused_resources, [pauseFixture.id])
        XCTAssertEqual(router.resources.first?.availability, "Paused")
        XCTAssertEqual(router.status?.sharing_paused, true)
        try await router.pause(false)
        await router.refresh()
        XCTAssertTrue(router.sharingPaused)
        XCTAssertTrue(router.resources.first?.isPaused == true)
        try await router.pauseSharing(false)
        try await router.pauseResource(pauseFixture.id, paused: false)
        await router.refresh()
        XCTAssertFalse(router.sharingPaused)
        XCTAssertEqual(router.resources.first?.isPaused, false)
        try await router.pause(true)
        await router.refresh()
        XCTAssertEqual(router.status?.paused, true)
        var post = URLRequest(url: URL(string: status.endpoint + "/chat/completions")!)
        post.httpMethod = "POST"
        post.setValue("application/json", forHTTPHeaderField: "Content-Type")
        post.httpBody = Data(#"{"model":"auto","messages":[{"role":"user","content":"test-only privacy marker"}]}"#.utf8)
        let (_, declined) = try await URLSession.shared.data(for: post)
        XCTAssertEqual((declined as? HTTPURLResponse)?.statusCode, 503)
        var report = try await router.analytics(ReportQuery())
        for _ in 0..<10 where report.recent?.isEmpty != false {
            try await Task.sleep(for: .milliseconds(100))
            report = try await router.analytics(ReportQuery())
        }
        XCTAssertEqual(report.summary.failed, 1)
        XCTAssertEqual(report.recent?.first?.http_status, 503)
        XCTAssertNil(report.recent?.first?.ttft_ms)
        XCTAssertFalse(String(decoding: try JSONEncoder().encode(report), as: UTF8.self).contains("test-only privacy marker"))
        XCTAssertEqual(router.config?.device_name, "Isolated Mac integration test")

        // The fixture router itself supplies a listening loopback port for the TCP check.
        var backend = Backend()
        backend.name = "Loopback connection fixture"
        backend.base_url = status.endpoint
        backend.setModels(["fixture-model"])
        try await router.edit {
            $0.private_only = true
            $0.resources.append(backend)
        }
        await router.refresh()
        XCTAssertTrue(router.privateInference)
        let connection = try await router.checkConnection(to: backend.id)
        XCTAssertTrue(connection.reachable, connection.detail)
        XCTAssertEqual(connection.transport, "Loopback")
        XCTAssertNotNil(connection.checkedDate)
    }

    @MainActor
    func testSharingAndTrayResources() async throws {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: home); FixtureProtocol.handler = nil }
        try Data("fixture-token".utf8).write(to: home.appendingPathComponent("admin.token"))
        let settings = URLSessionConfiguration.ephemeral
        settings.protocolClasses = [FixtureProtocol.self]
        let router = Router(homeOverride: home, customSession: URLSession(configuration: settings))
        let config = Data(configJSON.replacingOccurrences(of: #""contribute":false"#, with: #""contribute":true"#).utf8)
        let status = Data(statusJSON
            .replacingOccurrences(of: #""enrolled":true"#, with: #""enrolled":true,"sharing_paused":false"#)
            .replacingOccurrences(of: #""online":true"#, with: #""online":true,"paused":false"#)
            .replacingOccurrences(of: #""online":false"#, with: #""online":false,"paused":true"#).utf8)
        FixtureProtocol.handler = { $0.url?.path == "/admin/status" ? status : config }
        await router.refresh()
        XCTAssertTrue(router.canPauseSharing)
        XCTAssertFalse(router.sharingPaused)
        XCTAssertEqual(router.resources.last?.availability, "Paused")
        XCTAssertEqual(router.resources.last?.availabilityDetail(privateOnly: false), "Skipped on this Mac only.")
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_TRAY"] {
            _ = NSApplication.shared
            let view = NSHostingView(rootView: Tray(router: router, open: { _ in }).background(Ink.card))
            let rect = CGRect(origin: .zero, size: view.fittingSize)
            view.frame = rect
            let window = NSWindow(contentRect: rect, styleMask: [.borderless], backing: .buffered, defer: false)
            window.contentView = view
            view.layoutSubtreeIfNeeded()
            let bitmap = try XCTUnwrap(view.bitmapImageRepForCachingDisplay(in: rect))
            view.cacheDisplay(in: rect, to: bitmap)
            try XCTUnwrap(bitmap.representation(using: .png, properties: [:])).write(to: URL(fileURLWithPath: path))
        }
    }

    @MainActor
    func testPrivateInferenceAndExplicitConnectionCheck() async throws {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: home); FixtureProtocol.handler = nil }
        try Data("fixture-token".utf8).write(to: home.appendingPathComponent("admin.token"))
        let settings = URLSessionConfiguration.ephemeral
        settings.protocolClasses = [FixtureProtocol.self]
        let router = Router(homeOverride: home, customSession: URLSession(configuration: settings))
        var config = Data(configJSON.utf8)
        let status = Data(statusJSON.utf8)
        var checks = 0
        FixtureProtocol.handler = { request in
            XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer fixture-token")
            switch (request.httpMethod, request.url?.path) {
            case ("GET", "/admin/status"): return status
            case ("GET", "/admin/config"): return config
            case ("PUT", "/admin/config"):
                let body = try FixtureProtocol.jsonBody(request)
                config = try JSONSerialization.data(withJSONObject: body)
                return Data("{}".utf8)
            case ("POST", "/admin/reachability"):
                let body = try FixtureProtocol.jsonBody(request)
                XCTAssertEqual(body as? [String: String], ["resource_id": "asleep"])
                checks += 1
                return Data(#"{"reachable":false,"transport":"Tailscale","path":"unknown","detail":"Relay is offline","checked_at":"2026-12-12T12:34:56.789Z"}"#.utf8)
            default: throw LocalError.message("Unexpected request in connection fixture")
            }
        }
        await router.refresh()
        XCTAssertNil(router.config?.private_only)
        try await router.edit { $0.private_only = true }
        await router.refresh()
        XCTAssertEqual(router.config?.private_only, true)
        XCTAssertEqual(checks, 0)
        let report = try await router.checkConnection(to: "asleep")
        XCTAssertFalse(report.reachable)
        XCTAssertEqual(report.transport, "Tailscale")
        XCTAssertEqual(report.path, "unknown")
        XCTAssertEqual(report.detail, "Relay is offline")
        XCTAssertNotNil(report.checkedDate)
        XCTAssertEqual(checks, 1)
        XCTAssertEqual(router.config?.private_only, true)
        try await router.edit { $0.private_only = false }
        await router.refresh()
        XCTAssertEqual(router.config?.private_only, false)
        XCTAssertEqual(checks, 1)
    }

    @MainActor
    func testLoopbackOnly() {
        XCTAssertEqual(Router.adminURL(listen: "127.0.0.1:9111").port, 9111)
        for value in ["example.test:1234","me@localhost:9111","localhost:9111/path","localhost:9111?x=1"] {
            XCTAssertEqual(Router.adminURL(listen: value).absoluteString, "http://127.0.0.1:11458")
        }
    }

    @MainActor
    func testStatusAndLegacyPoolEdits() async throws {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: home); FixtureProtocol.handler = nil }
        try Data("test-token\n".utf8).write(to: home.appendingPathComponent("admin.token"))
        let sessionConfig = URLSessionConfiguration.ephemeral
        sessionConfig.protocolClasses = [FixtureProtocol.self]
        let statusData = Data(statusJSON.utf8), configData = Data(configJSON.utf8)
        FixtureProtocol.handler = { request in
            XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer test-token")
            if request.url?.path == "/admin/status" { return statusData }
            XCTAssertEqual(request.url?.path, "/admin/config")
            if request.httpMethod == "PUT" {
                let json = try FixtureProtocol.jsonBody(request)
                XCTAssertNil(json["private_only"])
                XCTAssertEqual(json["extension_field"] as? Int, 9)
                XCTAssertEqual(json["share_analytics"] as? Bool, false)
                let pools = try XCTUnwrap(json["pools"] as? [[String: Any]])
                XCTAssertEqual(pools.first?["strategy"] as? String, "least_busy")
                return Data("{}".utf8)
            }
            return configData
        }
        let router = Router(homeOverride: home, customSession: URLSession(configuration: sessionConfig))
        await router.refresh()
        XCTAssertEqual(router.online.count, 2)
        XCTAssertEqual(router.resources.count, 4)
        XCTAssertEqual(router.teamResources.map(\.id), ["gpu", "asleep"])
        let offlinePeer = try XCTUnwrap(router.teamResources.last)
        XCTAssertEqual(offlinePeer.availability, "Offline")
        XCTAssertEqual(offlinePeer.device_name, "Office Mac mini")
        XCTAssertTrue(offlinePeer.availableModels.isEmpty)
        XCTAssertNil(offlinePeer.currentCapacity)
        XCTAssertNil(offlinePeer.availabilityDetail(privateOnly: false))
        XCTAssertEqual(router.workloads.count, 1)
        XCTAssertEqual(router.resources.first { $0.id == "gpu" }?.availability, "Busy")
        XCTAssertEqual(router.resources.first { $0.id == "cloud" }?.availability, "Online")
        XCTAssertEqual(router.resources.first { $0.id == "mac" }?.availability, "Offline")
        let legacyBackend = try JSONDecoder().decode(Backend.self, from: Data(#"{"id":"old","name":"Legacy","kind":"llama","base_url":"http://127.0.0.1:8080/v1","model":"local","api_key_env":"","rpm":0,"monthly_usd":0}"#.utf8))
        XCTAssertEqual(legacyBackend.concurrentLimit, 1)
        XCTAssertEqual(router.resources.first { $0.id == "mac" }?.detail, "Model server is offline")
        XCTAssertEqual(router.resources.first { $0.id == "cloud" }?.key_limit_usd, 10)
        XCTAssertEqual(router.resources.first { $0.id == "cloud" }?.key_used_usd, 0.598)
        XCTAssertNil(router.resources.first { $0.id == "gpu" }?.key_limit_usd)
        XCTAssertEqual(router.config?.resources.count, 0)
        XCTAssertEqual(router.config?.share_analytics, false)
        XCTAssertNil(router.config?.pools.first?.strategy)
        try await router.edit { $0.pools[0].strategy = "least_busy" }

        // Opt in to a fixture-only render without starting the app or its helper.
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_FIXTURE"] {
            _ = NSApplication.shared
            let rect = CGRect(x: 0, y: 0, width: 960, height: 660)
            let view = NSHostingView(rootView: Dashboard(router: router).frame(width: rect.width, height: rect.height))
            view.frame = rect
            let window = NSWindow(contentRect: rect, styleMask: [.borderless], backing: .buffered, defer: false)
            window.contentView = view
            view.layoutSubtreeIfNeeded()
            let bitmap = try XCTUnwrap(view.bitmapImageRepForCachingDisplay(in: rect))
            view.cacheDisplay(in: rect, to: bitmap)
            let png = try XCTUnwrap(bitmap.representation(using: .png, properties: [:]))
            try png.write(to: URL(fileURLWithPath: path))
        }
    }
}
