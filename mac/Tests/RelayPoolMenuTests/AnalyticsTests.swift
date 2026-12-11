import XCTest
import SwiftUI
@testable import RelayPoolMenu

final class AnalyticsTests: XCTestCase {
    private func reportData() throws -> Data {
        let date = Date(timeIntervalSince1970: 1796950800)
        let formatter = ISO8601DateFormatter()
        let values = [1, 4, 1, 0, 0, 2, 2, 5, 6, 3, 9, 8, 6, 9, 4, 3, 3, 8, 5, 5, 3, 1, 4, 3]
        let series = values.enumerated().map { index, value -> [String: Any] in
            ["start": formatter.string(from: date.addingTimeInterval(Double(index * 3600))), "requests": value,
             "failed": [8, 11].contains(index) ? 1 : 0, "output_tokens": 84 * value]
        }
        let total = values.reduce(0, +)
        let recent: [[String: Any]] = [
            ["id":"fixture-trace","started_at":formatter.string(from: date),"role":"client","pool":"writing","model":"preview-model","resource":"Studio desktop","status":"success","http_status":200,"duration_ms":412,"ttft_ms":83,"input_tokens":110,"output_tokens":84,"attempts":[["model":"preview-model","resource":"MacBook Pro","duration_ms":1,"reason":"all slots occupied","status":429],["model":"preview-model","resource":"Studio desktop","duration_ms":411,"reason":"","status":200]]]
        ]
        let json: [String: Any] = [
            "scope":"local","hours":24,"truncated":false,
            "summary":["requests":total,"succeeded":total-3,"failed":2,"cancelled":1,"fallback_requests":5,"busy_skips":7,"input_tokens":total * 110,"output_tokens":total * 84,"usage_samples":total-3,"input_samples":total-3,"output_samples":total-3,"cost_usd":0,"cost_samples":0,"latency_p50_ms":412,"latency_p95_ms":1025,"ttft_p50_ms":83,"ttft_p95_ms":161,"ttft_samples":46,"output_tokens_per_second":57.3,"throughput_samples":41],
            "series":series,"recent":recent,
            "by_model":[["name":"preview-model","requests":total,"failed":2,"output_tokens":total*84,"latency_p95_ms":1025]],
            "by_resource":[["name":"Studio desktop","requests":total,"failed":2,"output_tokens":total*84,"latency_p95_ms":1025]],
            "by_pool":[["name":"writing","requests":total,"failed":2,"output_tokens":total*84,"latency_p95_ms":1025]]
        ]
        return try JSONSerialization.data(withJSONObject: json)
    }

    func testScopeAndMissingMeasurements() throws {
        var query = ReportQuery()
        query.scope = "team"
        query.role = "contributor"
        query.resource = "Studio / desktop"
        XCTAssertNil(query.items.first { $0.name == "role" })
        XCTAssertEqual(query.items.first { $0.name == "resource" }?.value, "Studio / desktop")
        var raw = try XCTUnwrap(JSONSerialization.jsonObject(with: reportData()) as? [String: Any])
        var summary = try XCTUnwrap(raw["summary"] as? [String: Any])
        summary["ttft_p50_ms"] = NSNull()
        raw["summary"] = summary
        let report = try JSONDecoder().decode(AnalyticsReport.self, from: JSONSerialization.data(withJSONObject: raw))
        XCTAssertNil(report.summary.ttft_p50_ms)
        XCTAssertEqual(knownTokens(0, samples: 1), 0)
        XCTAssertNil(knownTokens(0, samples: 0))
        XCTAssertNil(knownTokens(0, samples: nil))
        XCTAssertEqual(knownTokens(123, samples: nil), 123)
        XCTAssertEqual(report.summary.cost_samples, 0)
        XCTAssertNil(report.recent?.first?.cost_usd)
        XCTAssertEqual(report.recent?.first?.attempts?.first?.reason, "all slots occupied")
    }

    @MainActor
    func testAnalyticsRequestAndRender() async throws {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: home); FixtureProtocol.handler = nil }
        try Data("fixture-token\n".utf8).write(to: home.appendingPathComponent("admin.token"))
        let fixture = try reportData()
        let sessionConfig = URLSessionConfiguration.ephemeral
        sessionConfig.protocolClasses = [FixtureProtocol.self]
        let router = Router(homeOverride: home, customSession: URLSession(configuration: sessionConfig))
        FixtureProtocol.handler = { request in
            XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer fixture-token")
            XCTAssertEqual(request.url?.path, "/admin/analytics")
            let items = URLComponents(url: request.url!, resolvingAgainstBaseURL: false)?.queryItems
            XCTAssertEqual(items?.first { $0.name == "model" }?.value, "org/model name")
            XCTAssertEqual(items?.first { $0.name == "role" }?.value, "contributor")
            return fixture
        }
        var query = ReportQuery()
        query.model = "org/model name"
        query.role = "contributor"
        let report = try await router.analytics(query)
        XCTAssertEqual(report.series?.count, 24)
        XCTAssertEqual(report.summary.latency_p95_ms, 1025)
        XCTAssertEqual(report.summary.output_tokens_per_second, 57.3)
        if let path = ProcessInfo.processInfo.environment["RELAYPOOL_RENDER_ANALYTICS"] {
            _ = NSApplication.shared
            let rect = CGRect(x: 0, y: 0, width: 790, height: 1160)
            let content = VStack(alignment: .leading, spacing: 14) {
                Text("Analytics").font(.system(size: 31, weight: .semibold))
                Text("This device · 24 hours · Preview data").font(.callout).foregroundStyle(.secondary)
                AnalyticsContent(report: report, hours: 24)
                Spacer()
            }.padding(25).frame(width: rect.width, height: rect.height).background(Ink.canvas)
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
