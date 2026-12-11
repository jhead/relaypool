import SwiftUI
import Charts

struct ReportQuery: Equatable {
    var scope = "local"
    var hours = 24
    var role = "client"
    var pool = ""
    var model = ""
    var resource = ""
    var items: [URLQueryItem] {
        var values = [URLQueryItem(name: "scope", value: scope), URLQueryItem(name: "hours", value: String(hours))]
        if scope == "local" { values.append(URLQueryItem(name: "role", value: role)) }
        for (key, value) in [("pool", pool), ("model", model), ("resource", resource)] where !value.isEmpty {
            values.append(URLQueryItem(name: key, value: value))
        }
        return values
    }
}

private func number(_ value: Int?) -> String {
    value.map { $0.formatted(.number) } ?? "—"
}

func knownTokens(_ total: Int, samples: Int?) -> Int? {
    if let samples { return samples > 0 ? total : nil }
    return total > 0 ? total : nil
}

private func duration(_ milliseconds: Double?) -> String {
    guard let milliseconds, milliseconds.isFinite, milliseconds >= 0 else { return "—" }
    return milliseconds < 1000
        ? String(format: "%.0f ms", milliseconds)
        : String(format: "%.2f s", milliseconds / 1000)
}

private func timestamp(_ raw: String) -> Date? {
    (try? Date(raw, strategy: .iso8601)) ?? (try? Date(raw, strategy: .iso8601.time(includingFractionalSeconds: true)))
}

private struct Metric: View {
    let title: String
    let value: String
    var detail: String?
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(title).font(.callout).foregroundStyle(.secondary)
            Text(value).font(.system(size: 21, weight: .semibold)).monospacedDigit().lineLimit(1).minimumScaleFactor(0.65)
            if let detail { Text(detail).font(.caption).foregroundStyle(.secondary) }
        }.frame(maxWidth: .infinity, alignment: .leading).accessibilityElement(children: .combine)
    }
}

private struct SplitMetrics<Content: View>: View {
    @ViewBuilder let content: Content
    var body: some View {
        HStack(alignment: .top, spacing: 15) { content }
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct ReportFilter: View {
    let label: String
    let options: [(String, String)]
    @Binding var selection: String
    var body: some View {
        Picker(label, selection: $selection) {
            Text("All " + label.lowercased()).tag("")
            ForEach(options, id: \.0) { value, title in
                Text(title).tag(value)
            }
        }.labelsHidden().accessibilityLabel(label)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private enum Dimension: String, CaseIterable, Identifiable {
    case resource = "Resource"
    case model = "Model"
    case pool = "Pool"
    var id: Self { self }
}

struct ReportMetric: Codable {
    let requests, succeeded, failed, cancelled, fallback_requests, busy_skips: Int
    let input_tokens, output_tokens, usage_samples, cost_samples, ttft_samples: Int
    let cost_usd: Double
    let input_samples, output_samples: Int?
    let output_tokens_per_second: Double?
    let throughput_samples: Int?
    let latency_p50_ms, latency_p95_ms, ttft_p50_ms, ttft_p95_ms: Double?
}

struct ReportGroup: Codable, Identifiable {
    let name: String
    let requests, failed, output_tokens: Int
    let output_samples: Int?
    let latency_p95_ms: Double?
    var id: String { name }
}

struct ReportBucket: Codable, Identifiable {
    let start: String
    let requests, failed, output_tokens: Int
    var id: String { start }
}

struct ReportAttempt: Codable {
    let resource, model: String
    let status: Int
    let reason: String
    let duration_ms: Double
}

struct RequestTrace: Codable, Identifiable {
    let id, started_at, role, pool, model, resource, status: String
    let http_status: Int
    let duration_ms: Double
    let ttft_ms: Double?
    let input_tokens, output_tokens: Int?
    let cost_usd: Double?
    let attempts: [ReportAttempt]?
}

struct ReportSync: Codable {
    let enabled: Bool
    let pending: Int
    let last_upload_at: String?
    let error: String?
}

struct AnalyticsReport: Codable {
    let sync: ReportSync?
    let scope: String
    let hours: Int
    let summary: ReportMetric
    let series: [ReportBucket]?
    let by_model, by_resource, by_pool: [ReportGroup]?
    let recent: [RequestTrace]?
    let truncated: Bool
}

private struct ReportExport: Encodable {
    let filters: [String: String]
    let report: AnalyticsReport
    let exported_at: String
}

struct AnalyticsPage: View {
    @ObservedObject var router: Router
    @State private var query = ReportQuery()
    @State private var report: AnalyticsReport?
    @State private var issue: String?
    @State private var generation = 0
    @State private var knownModels: Set<String> = []
    @State private var knownPools: Set<String> = []
    @State private var knownResources: Set<String> = []
    @State private var lastRefresh: Date?
    private var revision: String {
        var components = URLComponents()
        components.queryItems = query.items
        return (components.percentEncodedQuery ?? "") + "#\(generation)"
    }
    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            HStack {
                Picker("Report scope", selection: $query.scope) {
                    Text("This device").tag("local")
                    Text("Team").tag("team")
                }.pickerStyle(.segmented).labelsHidden().accessibilityLabel("Report scope").frame(width: 180)
                Spacer()
                Picker("Time range", selection: $query.hours) {
                    Text("1 hour").tag(1); Text("24 hours").tag(24); Text("7 days").tag(168); Text("30 days").tag(720)
                }.labelsHidden().fixedSize().accessibilityLabel("Report time range")
                Button { generation += 1 } label: { Image(systemName: "arrow.clockwise") }
                    .accessibilityLabel("Refresh report").help("Refresh report")
                Button { export() } label: { Image(systemName: "square.and.arrow.up") }
                    .disabled(report == nil).accessibilityLabel("Export report JSON").help("Export filtered report as JSON")
            }
            if query.scope == "team" {
                Text("Participating devices enable “Share request metrics with team” in Team.").font(.caption).foregroundStyle(.secondary)
            }
            if query.scope == "local" {
                Picker("Requests", selection: $query.role) {
                    Text("Routed by this device").tag("client")
                    Text("Served for teammates").tag("contributor")
                }.fixedSize()
            }
            HStack(spacing: 8) {
                ReportFilter(label: "Pools", options: choices(knownPools, query.pool), selection: $query.pool)
                ReportFilter(label: "Models", options: choices(knownModels, query.model), selection: $query.model)
                ReportFilter(label: "Resources", options: choices(knownResources, query.resource), selection: $query.resource)
                if !query.pool.isEmpty || !query.model.isEmpty || !query.resource.isEmpty {
                    Button("Clear") { query.pool = ""; query.model = ""; query.resource = "" }.controlSize(.small)
                }
            }
            if let issue {
                Panel {
                    EmptyMessage(icon: "chart.bar.xaxis", title: report == nil ? "Report unavailable" : "Couldn’t refresh report", message: issue)
                }
            }
            if let report {
                if query.scope == "team", let sync = report.sync {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 6) {
                            Image(systemName: sync.enabled ? "arrow.up.circle" : "pause.circle")
                            Text(sync.enabled ? "Sharing on this device" : "Sharing off on this device")
                            if sync.pending > 0 { Text("· \(sync.pending) awaiting upload") }
                            if let raw = sync.last_upload_at, let date = timestamp(raw) {
                                Text("· Last upload " + date.formatted(date: .abbreviated, time: .shortened))
                            }
                        }
                        if let issue = sync.error, !issue.isEmpty {
                            Text(issue).foregroundStyle(Ink.warning).textSelection(.enabled)
                        }
                    }.font(.caption).foregroundStyle(.secondary)
                }
                if report.truncated {
                    Label("The reporting limit was reached. Narrow the time range or filters to see a complete result.", systemImage: "line.3.horizontal.decrease.circle")
                        .font(.callout).foregroundStyle(Ink.warning)
                }
                AnalyticsContent(report: report, hours: query.hours)
                if let lastRefresh {
                    Text("Updated " + lastRefresh.formatted(date: .omitted, time: .standard)).font(.caption).foregroundStyle(.secondary)
                }
            } else if issue == nil {
                Panel { HStack { ProgressView().controlSize(.small); Text("Loading report…").foregroundStyle(.secondary) } }
            }
        }
        .onChange(of: query.scope) { _, _ in resetDimensions() }
        .onChange(of: query.role) { _, _ in resetDimensions() }
        .task(id: revision) {
            report = nil
            issue = nil
            if query.scope == "team", router.status?.enrolled != true {
                issue = "Enroll this device from Team to view team reports."
                return
            }
            let requested = query
            while !Task.isCancelled {
                do {
                    let incoming = try await router.analytics(requested)
                    guard !Task.isCancelled else { return }
                    report = incoming
                    issue = nil
                    lastRefresh = Date()
                    knownModels.formUnion(incoming.by_model?.map(\.name) ?? [])
                    knownPools.formUnion(incoming.by_pool?.map(\.name) ?? [])
                    knownResources.formUnion(incoming.by_resource?.map(\.name) ?? [])
                } catch {
                    guard !Task.isCancelled else { return }
                    issue = error.localizedDescription
                }
                try? await Task.sleep(for: .seconds(20))
            }
        }
    }
    private func choices(_ known: Set<String>, _ selected: String) -> [(String, String)] {
        known.union([selected]).filter { !$0.isEmpty }.sorted().map { ($0, $0) }
    }
    private func resetDimensions() {
        knownModels = []; knownPools = []; knownResources = []
        query.model = ""; query.pool = ""; query.resource = ""
    }
    private func export() {
        guard let report else { return }
        let filters = Dictionary(uniqueKeysWithValues: query.items.map { ($0.name, $0.value ?? "") })
        let panel = NSSavePanel()
        panel.allowedContentTypes = [.json]
        panel.nameFieldStringValue = "RelayPool-\(query.scope)-\(query.hours)h.json"
        panel.begin { response in
            guard response == .OK, let url = panel.url else { return }
            do {
                let encoder = JSONEncoder()
                encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
                let export = ReportExport(filters: filters, report: report, exported_at: ISO8601DateFormatter().string(from: Date()))
                try encoder.encode(export).write(to: url, options: .atomic)
            } catch { issue = error.localizedDescription }
        }
    }
}

struct AnalyticsContent: View {
    let report: AnalyticsReport
    let hours: Int
    @State private var dimension: Dimension = .resource
    @State private var failuresOnly = false
    @State private var selected: RequestTrace?
    private var m: ReportMetric { report.summary }
    private var groups: [ReportGroup] {
        switch dimension {
        case .resource: return report.by_resource ?? []
        case .model: return report.by_model ?? []
        case .pool: return report.by_pool ?? []
        }
    }
    var body: some View {
        Panel {
            SplitMetrics {
                Metric(title: "Requests", value: number(m.requests), detail: "\(m.succeeded) succeeded")
                Metric(title: "Failed", value: number(m.failed), detail: "\(m.cancelled) cancelled")
                Metric(title: "Fallbacks", value: number(m.fallback_requests), detail: "\(m.busy_skips) busy skips")
            }
            Divider().padding(.vertical, 6)
            SplitMetrics {
                Metric(title: "Reported input tokens", value: number(knownTokens(m.input_tokens, samples: m.input_samples)),
                       detail: m.input_samples.map { "\($0) reporting requests" })
                Metric(title: "Reported output tokens", value: number(knownTokens(m.output_tokens, samples: m.output_samples)),
                       detail: m.output_samples.map { "\($0) reporting requests" })
                Metric(title: "Reported cost", value: m.cost_samples > 0 ? m.cost_usd.formatted(.currency(code: "USD").precision(.fractionLength(2...6))) : "—",
                       detail: "\(m.cost_samples) reporting requests")
            }
            if m.input_samples == nil || m.output_samples == nil {
                Text("Token usage reported for \(m.usage_samples) requests.").font(.caption).foregroundStyle(.secondary)
            }
        }
        if m.requests == 0 {
            Panel {
                EmptyMessage(icon: "chart.bar.xaxis", title: "No matching requests", message: "Try a different range or filter, or send a request through this router.")
            }
        } else {
            SectionTitle(title: "Request volume")
            Panel { VolumeChart(buckets: report.series ?? [], hours: hours) }
            SectionTitle(title: "Timing")
            Panel {
                SplitMetrics {
                    Metric(title: "Latency · p50", value: duration(m.latency_p50_ms))
                    Metric(title: "Latency · p95", value: duration(m.latency_p95_ms))
                }
                Divider().padding(.vertical, 5)
                SplitMetrics {
                    Metric(title: "First token · p50", value: duration(m.ttft_p50_ms))
                    Metric(title: "First token · p95", value: duration(m.ttft_p95_ms))
                    Metric(title: "Generation speed", value: m.output_tokens_per_second.map { $0.formatted(.number.precision(.fractionLength(0...1))) + " tok/s" } ?? "—")
                }
                Text("First token measured for \(m.ttft_samples) requests · Generation speed measured for \(m.throughput_samples.map { String($0) } ?? "—") streams").font(.caption).foregroundStyle(.secondary).padding(.top, 5)
            }
            HStack {
                SectionTitle(title: "Breakdown")
                Spacer()
                Picker("Group by", selection: $dimension) {
                    ForEach(Dimension.allCases) { Text($0.rawValue).tag($0) }
                }.pickerStyle(.segmented).labelsHidden().accessibilityLabel("Group by").frame(width: 202)
            }
            Panel {
                if groups.isEmpty { Text("No matching groups").foregroundStyle(.secondary) }
                else {
                    Grid(alignment: .trailing, horizontalSpacing: 14, verticalSpacing: 9) {
                        GridRow {
                            Text(dimension.rawValue).gridColumnAlignment(.leading)
                            Text("Requests"); Text("Failed"); Text("Reported tokens"); Text("p95")
                        }.font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                        Divider()
                        ForEach(groups) { group in
                            GridRow {
                                Text(group.name.isEmpty ? "Unassigned" : group.name).lineLimit(2).frame(maxWidth: .infinity, alignment: .leading)
                                Text(number(group.requests))
                                Text(number(group.failed))
                                Text(number(knownTokens(group.output_tokens, samples: group.output_samples))).help("Reported output tokens")
                                Text(duration(group.latency_p95_ms))
                            }.font(.callout).monospacedDigit()
                        }
                    }
                }
            }
            HStack {
                SectionTitle(title: "Recent requests")
                Spacer()
                Toggle("Issues only", isOn: $failuresOnly).toggleStyle(.switch).controlSize(.small)
            }
            Panel {
                let traces = (report.recent ?? []).filter { !failuresOnly || $0.status != "success" || ($0.attempts?.count ?? 0) > 1 }
                if traces.isEmpty {
                    Text(failuresOnly ? "No issues in the recent request sample." : "Request details unavailable for this selection.").foregroundStyle(.secondary)
                }
                ForEach(Array(traces.enumerated()), id: \.element.id) { index, trace in
                    if index > 0 { Divider() }
                    Button { selected = trace } label: {
                        HStack(spacing: 10) {
                            Image(systemName: trace.status == "success" ? "checkmark.circle" : "exclamationmark.circle")
                                .foregroundStyle(trace.status == "success" ? Ink.teal : Ink.warning)
                            VStack(alignment: .leading, spacing: 3) {
                                Text(!trace.model.isEmpty ? trace.model : trace.pool).font(.callout.weight(.semibold)).lineLimit(1)
                                Text([trace.pool, trace.resource].filter { !$0.isEmpty }.joined(separator: " · ")).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                            }
                            Spacer()
                            Text(trace.status.capitalized).font(.caption)
                            Text(duration(trace.duration_ms)).font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                            Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
                        }.padding(.vertical, 4).contentShape(Rectangle())
                    }.buttonStyle(.plain)
                }
            }.sheet(item: $selected) { TraceDetails(trace: $0) }
        }
    }
}

private struct VolumeChart: View {
    let buckets: [ReportBucket]
    let hours: Int
    @State private var selectedDate: Date?
    private var points: [(date: Date, bucket: ReportBucket)] {
        buckets.compactMap { bucket in timestamp(bucket.start).map { ($0, bucket) } }
    }
    private var step: TimeInterval {
        let dates = points.map(\.date).sorted()
        return zip(dates.dropFirst(), dates).map { $0.timeIntervalSince($1) }.filter { $0 > 0 }.min() ?? Double(hours * 3600)
    }
    private var nearest: ReportBucket? {
        guard let selectedDate else { return nil }
        return points.min { abs($0.date.timeIntervalSince(selectedDate)) < abs($1.date.timeIntervalSince(selectedDate)) }?.bucket
    }
    var body: some View {
        if points.isEmpty {
            Text("Volume buckets are unavailable for this period.").font(.callout).foregroundStyle(.secondary)
        } else {
            let bucketWidth = step
            Chart(points, id: \.bucket.id) { point in
                let begin = point.date.addingTimeInterval(bucketWidth * 0.08)
                let end = point.date.addingTimeInterval(bucketWidth * 0.92)
                let other = max(0, point.bucket.requests - point.bucket.failed)
                RectangleMark(xStart: .value("Start", begin), xEnd: .value("End", end),
                              yStart: .value("Baseline", 0), yEnd: .value("Other requests", other))
                    .foregroundStyle(Ink.teal)
                if point.bucket.failed > 0 {
                    RectangleMark(xStart: .value("Start", begin), xEnd: .value("End", end),
                                  yStart: .value("Other requests", other), yEnd: .value("Total requests", point.bucket.requests))
                        .foregroundStyle(Ink.warning)
                }
            }
            .chartXSelection(value: $selectedDate)
            .chartXAxis { AxisMarks(values: .automatic(desiredCount: 5)) { value in
                AxisTick(); AxisValueLabel { if let date = value.as(Date.self) {
                    Text(date.formatted(date: hours > 24 ? .abbreviated : .omitted, time: hours > 24 ? .omitted : .shortened))
                } }
            } }
            .chartYAxis { AxisMarks(position: .leading, values: .automatic(desiredCount: 4)) { value in
                if let count = value.as(Double.self), count.rounded() == count {
                    AxisGridLine(); AxisValueLabel { Text(count.formatted(.number.precision(.fractionLength(0)))) }
                }
            } }
            .chartYScale(domain: 0...max(1, points.map { $0.bucket.requests }.max() ?? 1))
            .frame(height: 145)
            .accessibilityLabel("Request volume over time")
            HStack(spacing: 6) {
                if let nearest, let when = timestamp(nearest.start) {
                    Text(when, format: .dateTime.month().day().hour().minute())
                    Text("· \(nearest.requests) requests · \(nearest.failed) failed")
                } else {
                    StatusDot(color: Ink.teal); Text("Other requests")
                    StatusDot(color: Ink.warning).padding(.leading, 8); Text("Failed")
                }
            }.font(.caption).foregroundStyle(.secondary)
        }
    }
}

private struct TraceDetails: View {
    let trace: RequestTrace
    @Environment(\.dismiss) private var dismiss
    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("Request details").font(.title2.weight(.semibold))
                Spacer()
                Button("Done") { dismiss() }.keyboardShortcut(.cancelAction)
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    Text(trace.id).font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary).textSelection(.enabled)
                    Grid(alignment: .leading, horizontalSpacing: 20, verticalSpacing: 7) {
                        row("Status", trace.status.capitalized + (trace.http_status > 0 ? " · HTTP \(trace.http_status)" : ""))
                        if let when = timestamp(trace.started_at) { row("Started", when.formatted(date: .abbreviated, time: .standard)) }
                        row("Pool", trace.pool)
                        row("Resource", trace.resource)
                        row("Model", trace.model)
                        row("End-to-end latency", duration(trace.duration_ms))
                        row("Time to first token", duration(trace.ttft_ms))
                        row("Input / output tokens", number(trace.input_tokens) + " / " + number(trace.output_tokens))
                        row("Reported cost", trace.cost_usd?.formatted(.currency(code: "USD").precision(.fractionLength(2...6))) ?? "—")
                    }.font(.callout)
                    Divider()
                    SectionTitle(title: "Attempts", count: trace.attempts?.count)
                    if (trace.attempts ?? []).isEmpty { Text("No attempt details recorded.").font(.callout).foregroundStyle(.secondary) }
                    ForEach(Array((trace.attempts ?? []).enumerated()), id: \.offset) { index, attempt in
                        HStack(alignment: .top, spacing: 8) {
                            Text("\(index + 1)").font(.caption.monospacedDigit()).foregroundStyle(.secondary).frame(width: 15)
                            VStack(alignment: .leading, spacing: 3) {
                                Text(attempt.resource).font(.headline)
                                Text(attempt.model).font(.caption).foregroundStyle(.secondary)
                                if !attempt.reason.isEmpty {
                                    Text(attempt.reason).font(.caption).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                                }
                            }
                            Spacer()
                            VStack(alignment: .trailing, spacing: 3) {
                                if attempt.status > 0 { Text("HTTP \(attempt.status)").font(.callout) }
                                Text(duration(attempt.duration_ms)).font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                            }
                        }
                    }
                }.frame(maxWidth: .infinity, alignment: .leading)
            }
        }.padding(20).frame(width: 465, height: 510)
    }

    @ViewBuilder private func row(_ label: String, _ value: String) -> some View {
        GridRow {
            Text(label).foregroundStyle(.secondary)
            Text(value.isEmpty ? "—" : value).textSelection(.enabled)
        }
    }
}
