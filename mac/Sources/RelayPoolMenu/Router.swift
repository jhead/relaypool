import Foundation
import AppKit

private final class NoRedirects: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

@MainActor
final class Router: ObservableObject {
    let wake = WakeController()

    @Published private(set) var status: RouterStatus?
    @Published private(set) var config: RouterConfig?
    @Published private(set) var connection = "Starting router…"
    @Published private(set) var isConnecting = true
    @Published private(set) var managed = false
    @Published var notice: String?
    @Published var enrollment: Enrollment?
    @Published var invite: String?
    @Published var busy = false
    @Published var page: Page = .overview

    static func adminURL(listen: String?) -> URL {
        let fallback = URL(string: "http://127.0.0.1:11458")!
        guard let listen, let components = URLComponents(string: "http://" + listen),
              let hostname = components.host?.lowercased(),
              ["127.0.0.1", "localhost", "[::1]", "::1"].contains(hostname),
              let port = components.port, (1...65535).contains(port), components.path.isEmpty,
              components.user == nil, components.password == nil, components.query == nil,
              components.fragment == nil, let url = components.url else { return fallback }
        return url
    }
    private let adminBase: URL
    private let session: URLSession
    private let home: URL
    private var child: Process?
    private var helperLaunch: Task<Void, Never>?
    private var refreshLoop: Task<Void, Never>?
    private var refreshing = false
    var privateInference: Bool { config?.private_only ?? status?.private_only ?? false }
    var resources: [InventoryResource] { status?.resources ?? [] }
    var canPauseSharing: Bool { status?.enrolled == true && config?.contribute == true && status?.sharing_paused != nil }
    var sharingPaused: Bool { status?.sharing_paused == true || status?.paused == true }
    var teamResources: [InventoryResource] {
        resources.filter { !$0.local || config?.contribute == true }
    }
    var online: [InventoryResource] { resources.filter(\.online) }
    var workloads: [Workload] { status?.workloads ?? [] }
    var stateText: String {
        guard let status else {
            return isConnecting ? "Connecting" : "Disconnected"
        }
        return status.paused ? "Paused" : "Running"
    }
    var endpoint: String { status?.endpoint ?? "http://127.0.0.1:11458/v1" }

    init(homeOverride: URL? = nil, customSession: URLSession? = nil, listenOverride: String? = nil) {
        adminBase = Self.adminURL(listen: listenOverride ?? ProcessInfo.processInfo.environment["RELAYPOOL_LISTEN"])
        let settings = URLSessionConfiguration.ephemeral
        settings.connectionProxyDictionary = [:]
        settings.timeoutIntervalForRequest = 8
        settings.urlCache = nil
        settings.httpCookieStorage = nil
        session = customSession ?? URLSession(configuration: settings, delegate: NoRedirects(), delegateQueue: nil)
        if let homeOverride { home = homeOverride }
        else if let path = ProcessInfo.processInfo.environment["RELAYPOOL_HOME"], !path.isEmpty {
            home = URL(fileURLWithPath: path, isDirectory: true)
        } else {
            home = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".relaypool")
        }
    }

    func start() {
        guard refreshLoop == nil else { return }
        refreshLoop = Task { [weak self] in
            guard let self else { return }
            await self.refresh()
            if !Task.isCancelled, self.status == nil { self.startHelper() }
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(self.status == nil ? 1.5 : 3))
                guard !Task.isCancelled else { break }
                await self.refresh()
            }
        }
    }

    func stop() {
        helperLaunch?.cancel()
        helperLaunch = nil
        refreshLoop?.cancel()
        refreshLoop = nil
        if let child, child.isRunning { child.terminate() }
    }

    func startHelper() {
        guard helperLaunch == nil, child?.isRunning != true else { return }
        let binary = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/relaypool")
        guard FileManager.default.isExecutableFile(atPath: binary.path) else {
            isConnecting = false
            connection = "Start relaypool serve, or open the packaged RelayPool app."
            return
        }
        isConnecting = true
        connection = "Starting router…"
        helperLaunch = Task {
            defer { helperLaunch = nil }
            do {
                let environment = try await Secrets.environment()
                guard !Task.isCancelled, status == nil else { return }
                try launchHelper(binary, environment: environment)
            } catch {
                isConnecting = false
                connection = error.localizedDescription
            }
        }
    }

    private func launchHelper(_ binary: URL, environment: [String: String]) throws {
        let process = Process()
        process.executableURL = binary
        process.arguments = ["serve"]
        process.environment = ProcessInfo.processInfo.environment.merging(environment) { _, key in key }
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        process.terminationHandler = { [weak self] ended in
            Task { @MainActor in
                guard let self, self.child === ended else { return }
                self.child = nil
                self.managed = false
                if ended.terminationStatus != 0, self.status == nil {
                    self.isConnecting = false
                    self.connection = "The local router exited. Run relaypool serve in Terminal for details."
                }
            }
        }
        try process.run()
        child = process
        managed = true
        connection = "Connecting to local router…"
    }

    func restartManaged() async {
        guard let old = child, old.isRunning else { return }
        old.terminate()
        for _ in 0..<50 {
            if !old.isRunning { break }
            try? await Task.sleep(for: .milliseconds(100))
        }
        guard !old.isRunning else { notice = "Router is still stopping. Reopen the app after active requests finish."; return }
        child = nil
        status = nil
        startHelper()
    }

    private func request(_ path: String, method: String = "GET", body: Data? = nil, query: [URLQueryItem] = []) async throws -> Data {
        let token: String
        let tokenFile = home.appendingPathComponent("admin.token")
        do {
            token = try await Task.detached {
                try String(contentsOf: tokenFile, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
            }.value
        }
        catch { throw LocalError.message("Waiting for the local router to create its admin token.") }
        var components = URLComponents(url: adminBase.appendingPathComponent("admin/" + path), resolvingAgainstBaseURL: false)!
        if !query.isEmpty { components.queryItems = query }
        var request = URLRequest(url: components.url!)
        request.httpMethod = method
        request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        if let body { request.setValue("application/json", forHTTPHeaderField: "Content-Type"); request.httpBody = body }
        let (data, result) = try await session.data(for: request)
        guard let response = result as? HTTPURLResponse, (200..<300).contains(response.statusCode) else {
            struct Issue: Decodable { struct Detail: Decodable { let message: String }; let error: Detail }
            let reason = (try? JSONDecoder().decode(Issue.self, from: data))?.error.message
            throw LocalError.message(reason ?? "Router request failed (\((result as? HTTPURLResponse)?.statusCode ?? 0)).")
        }
        return data
    }

    func refresh() async {
        guard !refreshing else { return }
        refreshing = true
        defer { refreshing = false }
        do {
            let next = try JSONDecoder().decode(RouterStatus.self, from: await request("status"))
            if next.enrolled { enrollment = nil }
            status = next
            isConnecting = false
            connection = "Connected"
            config = try JSONDecoder().decode(RouterConfig.self, from: await request("config"))
        } catch {
            isConnecting = helperLaunch != nil
            if !isConnecting && (status != nil || ["Connected", "Starting router…", "Connecting to local router…"].contains(connection)) {
                connection = error.localizedDescription
            }
            status = nil
            config = nil
        }
    }

    func act(_ action: @escaping @MainActor () async throws -> Void) {
        guard !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                try await action()
                await refresh()
            } catch { notice = error.localizedDescription }
        }
    }

    func discoverLocal() async throws -> [LocalEndpoint] {
        try JSONDecoder().decode([LocalEndpoint].self, from: await request("discover"))
    }

    func discoverModels(_ target: CatalogTarget) async throws -> BackendCatalog {
        let data = try await request("models", method: "POST", body: JSONEncoder().encode(target))
        return try JSONDecoder().decode(BackendCatalog.self, from: data)
    }

    func checkConnection(to resourceID: String) async throws -> ReachabilityResult {
        let data = try await request("reachability", method: "POST", body: JSONEncoder().encode(["resource_id": resourceID]))
        return try JSONDecoder().decode(ReachabilityResult.self, from: data)
    }

    func pause(_ paused: Bool) async throws {
        _ = try await request("pause", method: "POST", body: JSONEncoder().encode(["paused": paused]))
    }

    func pauseResource(_ id: String, paused: Bool) async throws {
        let body = try JSONSerialization.data(withJSONObject: ["scope": "resource", "paused": paused, "resource_id": id])
        _ = try await request("pause", method: "POST", body: body)
    }
    func pauseSharing(_ paused: Bool) async throws {
        let body = try JSONSerialization.data(withJSONObject: ["scope": "sharing", "paused": paused])
        _ = try await request("pause", method: "POST", body: body)
    }

    // Edit against fresh configuration so changing one screen preserves unrelated settings.
    func edit(_ change: (inout RouterConfig) throws -> Void) async throws {
        let oldData = try await request("config")
        var next = try JSONDecoder().decode(RouterConfig.self, from: oldData)
        try change(&next)
        var raw = try JSONSerialization.jsonObject(with: oldData) as? [String: Any] ?? [:]
        let encoded = try JSONEncoder().encode(next)
        let known = try JSONSerialization.jsonObject(with: encoded) as? [String: Any] ?? [:]
        raw.merge(known) { _, new in new }
        _ = try await request("config", method: "PUT", body: JSONSerialization.data(withJSONObject: raw))
        config = next
    }
    func analytics(_ query: ReportQuery) async throws -> AnalyticsReport {
        let data = try await request("analytics", query: query.items)
        return try JSONDecoder().decode(AnalyticsReport.self, from: data)
    }
    func beginEnrollment() async throws {
        enrollment = try JSONDecoder().decode(Enrollment.self, from: await request("enroll/start", method: "POST", body: Data("{}".utf8)))
    }
    func makeInvite() async throws {
        invite = try JSONDecoder().decode(Invite.self, from: await request("invites", method: "POST", body: Data("{}".utf8))).code
    }
    func join(_ code: String) async throws {
        _ = try await request("invites/join", method: "POST", body: JSONEncoder().encode(["code": code]))
        invite = nil
    }
}
