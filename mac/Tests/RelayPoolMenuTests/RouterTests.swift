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
}

final class RouterTests: XCTestCase {
    private let statusJSON = """
    {"paused":false,"enrolled":true,"endpoint":"http://127.0.0.1:11458/v1","team":{"id":"fixture","name":"Preview team"},"stats":{"devices":7,"resources":12},"workloads":[{"id":"w","pool":"daily","resource":"gpu","started_at":"2026-12-11T10:00:00Z","status":"completed"}],"resources":[{"id":"gpu","name":"Studio desktop","kind":"llama","model":"qwen-instruct","online":true,"device_name":"RTX 4070 SUPER","local":false,"max_concurrent":2,"in_flight":2},{"id":"mac","name":"MacBook Pro","kind":"llama","model":"local-assistant","online":false,"device_name":"M4 Max","local":true,"detail":"Model server is offline"},{"id":"cloud","name":"OpenRouter","kind":"openrouter","model":"capped-fallback","online":true,"device_name":"MacBook Pro","local":true,"reserved_usd":0.10625,"max_concurrent":4,"in_flight":1}]}
    """
    private let configJSON = """
    {"control_url":"https://example.test","device_name":"MacBook Pro","contribute":false,"peer_listen":"127.0.0.1:11459","advertise_url":"","resources":null,"pools":[{"name":"daily","members":["gpu","mac"]}],"extension_field":9}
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
        try await router.pause(true)
        try await router.edit { $0.device_name = "Isolated Mac integration test" }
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
                var body = request.httpBody ?? Data()
                if let stream = request.httpBodyStream {
                    stream.open(); defer { stream.close() }
                    var buffer = [UInt8](repeating: 0, count: 1024)
                    while true { let n = stream.read(&buffer, maxLength: buffer.count); if n <= 0 { break }; body.append(buffer, count: n) }
                }
                let json = try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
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
        XCTAssertEqual(router.workloads.count, 1)
        XCTAssertEqual(router.resources.first { $0.id == "gpu" }?.availability, "Busy")
        XCTAssertEqual(router.resources.first { $0.id == "cloud" }?.availability, "Online")
        XCTAssertEqual(router.resources.first { $0.id == "mac" }?.availability, "Offline")
        let legacyBackend = try JSONDecoder().decode(Backend.self, from: Data(#"{"id":"old","name":"Legacy","kind":"llama","base_url":"http://127.0.0.1:8080/v1","model":"local","api_key_env":"","rpm":0,"monthly_usd":0}"#.utf8))
        XCTAssertEqual(legacyBackend.concurrentLimit, 1)
        XCTAssertEqual(router.resources.first { $0.id == "mac" }?.detail, "Model server is offline")
        XCTAssertEqual(router.resources.first { $0.id == "cloud" }?.reserved_usd, 0.10625)
        XCTAssertNil(router.resources.first { $0.id == "gpu" }?.reserved_usd)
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
