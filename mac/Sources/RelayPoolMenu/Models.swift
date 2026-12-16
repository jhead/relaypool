import Foundation

struct Team: Codable { var id = ""; var name = "" }
struct NetworkTotals: Codable { var devices = 0; var resources = 0 }
struct InventoryResource: Codable, Identifiable {
    var id: String
    var name: String
    var kind: String
    var model: String
    var models: [String]?
    var availableModels: [String] {
        guard online else { return [] }
        return models ?? (model.isEmpty ? [] : [model])
    }
    var paused: Bool?
    var isPaused: Bool { paused == true }
    var online: Bool
    var device_name: String
    var local: Bool
    var private_eligible: Bool?
    var detail: String?
    var key_limit_usd: Double?
    var key_used_usd: Double?
    var max_concurrent: Int?
    var in_flight: Int?
    var currentCapacity: (active: Int, limit: Int)? {
        guard online, let max_concurrent, max_concurrent > 0, let in_flight else { return nil }
        return (in_flight, max_concurrent)
    }
    func availabilityDetail(privateOnly: Bool) -> String? {
        if isPaused {
            if local, let in_flight, in_flight > 0 { return "Finishing \(in_flight) active \(in_flight == 1 ? "request" : "requests")." }
            return local ? nil : "Skipped on this Mac only."
        }
        if privateOnly && private_eligible == false {
            return detail.flatMap { $0.isEmpty ? nil : $0 } ?? "Excluded by private inference on this Mac."
        }
        guard online || local, let detail, !detail.isEmpty else { return nil }
        return detail
    }
    var full: Bool { currentCapacity.map { $0.active >= $0.limit } ?? false }
    var availability: String { isPaused ? "Paused" : !online ? "Offline" : full ? "Busy" : "Online" }
    var symbol: String { (kind == "openrouter" || kind == "openai_api") ? "cloud" : (local ? "laptopcomputer" : "desktopcomputer") }
}
struct Workload: Codable, Identifiable {
    var id: String
    var pool: String
    var resource: String
    var started_at: String
    var status: String
}

struct RouterStatus: Decodable {
    var paused: Bool
    var sharing_paused: Bool?
    var private_only: Bool?
    var team: Team?
    var enrolled: Bool
    var endpoint: String
    var resources: [InventoryResource]?
    var stats: NetworkTotals?
    var workloads: [Workload]?
    var cloud_error: String?
}

struct Backend: Codable, Identifiable, Equatable {
    var id = UUID().uuidString.lowercased()
    var name = ""
    var kind = "openai"
    var base_url = ""
    private(set) var model = ""
    private(set) var models: [String] = []
    var api_key_env = ""
    var rpm = 0
    var monthly_usd = 0.0
    var max_concurrent: Int?
    static let modelLimit = 256

    init() {}

    var keyAccount: String { "RELAYPOOL_BACKEND_" + id.replacingOccurrences(of: "-", with: "").uppercased() }

    var providerName: String? {
        switch kind {
        case "openrouter": "OpenRouter"
        case "openai_api": "OpenAI"
        default: nil
        }
    }

    static func openAI() -> Backend {
        var b = Backend()
        b.name = "OpenAI"
        b.kind = "openai_api"
        b.base_url = "https://api.openai.com/v1"
        b.max_concurrent = 4
        b.api_key_env = b.keyAccount
        return b
    }

    static func openRouter() -> Backend {
        var b = Backend()
        b.name = "OpenRouter"
        b.kind = "openrouter"
        b.base_url = "https://openrouter.ai/api/v1"
        b.max_concurrent = 4
        b.rpm = 10
        b.monthly_usd = 5
        b.api_key_env = b.keyAccount
        return b
    }

    private enum CodingKeys: String, CodingKey {
        case id, name, kind, base_url, model, models, api_key_env, rpm, monthly_usd, max_concurrent
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        name = try values.decode(String.self, forKey: .name)
        kind = try values.decode(String.self, forKey: .kind)
        base_url = try values.decode(String.self, forKey: .base_url)
        api_key_env = try values.decodeIfPresent(String.self, forKey: .api_key_env) ?? ""
        rpm = try values.decodeIfPresent(Int.self, forKey: .rpm) ?? 0
        monthly_usd = try values.decodeIfPresent(Double.self, forKey: .monthly_usd) ?? 0
        max_concurrent = try values.decodeIfPresent(Int.self, forKey: .max_concurrent)
        let configured = try values.decodeIfPresent([String].self, forKey: .models) ?? []
        let legacy = try values.decodeIfPresent(String.self, forKey: .model) ?? ""
        setModels(configured.isEmpty ? [legacy] : configured)
    }

    static func distinctModels(_ ids: [String]) -> [String] {
        var seen = Set<String>()
        return ids.filter { !$0.isEmpty && seen.insert($0).inserted }
    }

    mutating func setModels(_ ids: [String]) {
        models = Self.distinctModels(ids)
        model = models.first ?? ""
    }

    var concurrentLimit: Int {
        get { (max_concurrent ?? 0) > 0 ? max_concurrent! : providerName != nil ? 4 : 1 }
        set { max_concurrent = newValue }
    }
}
struct Pool: Codable, Identifiable, Equatable {
    var name: String
    var members: [String]
    var strategy: String? = nil
    var id: String { name }
}

struct RouterConfig: Codable {
    var control_url: String
    var device_name: String
    var contribute: Bool
    var sharing_paused: Bool?
    var paused_resources: [String]?
    var share_analytics: Bool
    var private_only: Bool?
    var peer_listen: String
    var advertise_url: String
    var resources: [Backend]
    var pools: [Pool]

    enum CodingKeys: String, CodingKey { case control_url, device_name, contribute, sharing_paused, paused_resources, share_analytics, private_only, peer_listen, advertise_url, resources, pools }
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        control_url = try values.decodeIfPresent(String.self, forKey: .control_url) ?? ""
        device_name = try values.decodeIfPresent(String.self, forKey: .device_name) ?? ""
        contribute = try values.decodeIfPresent(Bool.self, forKey: .contribute) ?? false
        sharing_paused = try values.decodeIfPresent(Bool.self, forKey: .sharing_paused)
        paused_resources = try values.decodeIfPresent([String].self, forKey: .paused_resources)
        share_analytics = try values.decodeIfPresent(Bool.self, forKey: .share_analytics) ?? false
        private_only = try values.decodeIfPresent(Bool.self, forKey: .private_only)
        peer_listen = try values.decodeIfPresent(String.self, forKey: .peer_listen) ?? ""
        advertise_url = try values.decodeIfPresent(String.self, forKey: .advertise_url) ?? ""
        resources = try values.decodeIfPresent([Backend].self, forKey: .resources) ?? []
        pools = try values.decodeIfPresent([Pool].self, forKey: .pools) ?? []
    }
}
struct Enrollment: Decodable { let user_code: String; let verification_uri: String }
struct Invite: Decodable { let code: String }

enum Page: String, CaseIterable, Identifiable {
    case overview = "Overview"
    case analytics = "Analytics"
    case pools = "Routing pools"
    case resources = "This device"
    case team = "Team"
    var id: Self { self }
    var symbol: String {
        switch self {
        case .overview: return "rectangle.grid.2x2"
        case .analytics: return "chart.bar.xaxis"
        case .pools: return "point.3.connected.trianglepath.dotted"
        case .resources: return "laptopcomputer"
        case .team: return "person.2"
        }
    }
}

enum LocalError: LocalizedError {
    case message(String)
    var errorDescription: String? { if case let .message(message) = self { return message }; return nil }
}

struct CatalogTarget: Codable, Equatable {
    let base_url: String
    let api_key_env: String
    let api_key: String
}

struct LocalEndpoint: Decodable, Identifiable {
    let engine: String
    let name: String
    let base_url: String
    let configured: Bool
    let detected: Bool
    let models: [String]
    var id: String { base_url }
    var draft: Backend {
        var b = Backend()
        b.name = name
        b.base_url = base_url
        b.max_concurrent = 1
        if detected && models.count == 1 { b.setModels(models) }
        return b
    }
}

struct BackendCatalog: Decodable {
    let base_url: String
    let models: [String]
}

struct ReachabilityResult: Decodable {
    let reachable: Bool
    let transport: String
    let path: String?
    let detail: String
    let checked_at: String

    var pathDescription: String? {
        switch path {
        case "derp": return "DERP relay"
        case "direct": return "Direct"
        case "peer-relay": return "Peer relay"
        case "unknown": return "Unknown"
        default: return path
        }
    }

    var checkedDate: Date? {
        RouterTimestamp.parse(checked_at)
    }
}

enum RouterTimestamp {
    private static let seconds = ISO8601DateFormatter()
    private static let fractional: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter
    }()

    static func parse(_ value: String) -> Date? {
        fractional.date(from: value) ?? seconds.date(from: value)
    }
}
