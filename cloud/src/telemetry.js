import { DASHBOARD_MEMBERSHIP } from "./dashboard-auth.js";
import { db, json, readJSON, requireValue } from "./common.js";

const DAY_MS = 86400000;
export const RETENTION_MS = 30 * DAY_MS;
const MAX_ROWS = 10000;
const STATUSES = new Set(["success", "error", "cancelled"]);
const REASONS = new Set(["completed", "capacity", "upstream", "unavailable", "cancelled", "interrupted", "rejected"]);
const DIMENSIONS = ["model", "resource", "pool"];
const UNASSIGNED = "(unassigned)";
const RFC3339 = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:Z|[+-]\d\d:\d\d)$/;

function label(value) {
  requireValue(typeof value === "string" && value.length <= 256 && !/[\x00-\x1f\x7f]/.test(value), 400, "Invalid reporting label");
  return value;
}
function integer(value, name, max, nullable = false) {
  if (nullable && value == null) return null;
  requireValue(Number.isSafeInteger(value) && value >= 0 && value <= max, 400, "Invalid " + name);
  return value;
}
function projectEvent(event, timestamp) {
  requireValue(event && event.role === "client", 400, "Only client request events can be reported");
  requireValue(typeof event.id === "string" && /^[A-Za-z0-9_-]{1,96}$/.test(event.id), 400, "Invalid request id");
  requireValue(typeof event.started_at === "string" && RFC3339.test(event.started_at), 400, "Invalid start time");
  const started = Date.parse(event.started_at);
  requireValue(Number.isFinite(started) && started >= timestamp - RETENTION_MS && started <= timestamp + 300000, 400, "Start time outside retention window");
  requireValue(STATUSES.has(event.status), 400, "Invalid request status");
  const cost = event.cost_usd ?? null;
  requireValue(cost === null || Number.isFinite(cost) && cost >= 0 && cost <= 1e6, 400, "Invalid request cost");
  requireValue(Array.isArray(event.attempts) && event.attempts.length <= 32, 400, "Send up to 32 attempts per request");
  const attempts = event.attempts.map(a => {
    requireValue(a && REASONS.has(a.reason), 400, "Invalid attempt reason");
    return { resource: label(a.resource), model: label(a.model), status: integer(a.status, "attempt status", 599),
      reason: a.reason, duration_ms: integer(a.duration_ms, "attempt duration", RETENTION_MS) };
  });
  return { id: event.id, started_ms: started, pool: label(event.pool), model: label(event.model), resource: label(event.resource),
    status: event.status, http_status: integer(event.http_status, "HTTP status", 599),
    duration_ms: integer(event.duration_ms, "duration", RETENTION_MS), ttft_ms: integer(event.ttft_ms, "TTFT", RETENTION_MS, true),
    input_tokens: integer(event.input_tokens, "input token count", 1e9, true), output_tokens: integer(event.output_tokens, "output token count", 1e9, true),
    cost_usd: cost, fallback: Number(attempts.length > 1), busy_skips: attempts.filter(a => a.reason === "capacity").length, attempts };
}

// Capturing the current team inside the write transaction prevents a concurrent
// invitation redemption or device revocation from redirecting buffered events.
const MEMBERSHIP = "SELECT u.team_id FROM users u JOIN devices d ON d.user_id=u.id WHERE d.id=?";
export async function ingest(request, env, device) {
  const { team_id, events } = await readJSON(request);
  requireValue(typeof team_id === "string" && team_id.length > 0 && team_id.length <= 128, 400, "Team id required");
  requireValue(Array.isArray(events) && events.length > 0 && events.length <= 50, 400, "Send 1–50 events");
  const timestamp = Date.now();
  const incoming = events.map(event => projectEvent(event, timestamp));
  const [membership, inserted] = await env.DB.batch([
    db(env, MEMBERSHIP, device.id),
    db(env, `INSERT INTO request_events(team_id,device_id,id,started_ms,pool,model,resource,status,http_status,duration_ms,
      ttft_ms,input_tokens,output_tokens,cost_usd,fallback,busy_skips,attempts)
      SELECT ?,?,value->>'$.id',value->>'$.started_ms',value->>'$.pool',value->>'$.model',value->>'$.resource',
      value->>'$.status',value->>'$.http_status',value->>'$.duration_ms',value->>'$.ttft_ms',value->>'$.input_tokens',
      value->>'$.output_tokens',value->>'$.cost_usd',value->>'$.fallback',value->>'$.busy_skips',value->'$.attempts'
      FROM json_each(?) WHERE ?=(${MEMBERSHIP})
      ON CONFLICT(team_id,device_id,id) DO NOTHING`, team_id, device.id, JSON.stringify(incoming), team_id, device.id)
  ]);
  requireValue(membership.results[0]?.team_id === team_id, 403, "Device is no longer in the reporting team");
  return json({ ok: true, inserted: inserted.meta.changes });
}

// Each report statement operates on the same snapshot in a D1 transaction.
// Only the newest MAX_ROWS matching events enter the percentile calculations.
// SQL performs the aggregations so Worker memory use is bounded by the result.
function summaryQuery() {
  return `, ranked AS (SELECT status,fallback,busy_skips,input_tokens,output_tokens,cost_usd,duration_ms,ttft_ms,
    ROW_NUMBER() OVER(ORDER BY duration_ms) AS dl, ROW_NUMBER() OVER(ORDER BY ttft_ms IS NULL,ttft_ms) AS tl,
    COUNT(*) OVER() AS n, COUNT(ttft_ms) OVER() AS t,
    (status='success' AND output_tokens>1 AND ttft_ms IS NOT NULL AND duration_ms>ttft_ms) AS measured_stream FROM sample)
    SELECT COUNT(*) AS requests, COALESCE(SUM(status='success'),0) AS succeeded,COALESCE(SUM(status='error'),0) AS failed,
    COALESCE(SUM(status='cancelled'),0) AS cancelled,COALESCE(SUM(fallback),0) AS fallback_requests,
    COALESCE(SUM(busy_skips),0) AS busy_skips,COALESCE(SUM(input_tokens),0) AS input_tokens,
    COALESCE(SUM(output_tokens),0) AS output_tokens,COALESCE(SUM(input_tokens IS NOT NULL OR output_tokens IS NOT NULL),0) AS usage_samples,
    COUNT(input_tokens) AS input_samples,COUNT(output_tokens) AS output_samples,
    COALESCE(SUM(cost_usd),0) AS cost_usd,COUNT(cost_usd) AS cost_samples,
    MAX(CASE WHEN dl=(50*n+99)/100 THEN duration_ms END) AS latency_p50_ms,
    MAX(CASE WHEN dl=(95*n+99)/100 THEN duration_ms END) AS latency_p95_ms,
    MAX(CASE WHEN tl=(50*t+99)/100 THEN ttft_ms END) AS ttft_p50_ms,
    MAX(CASE WHEN tl=(95*t+99)/100 THEN ttft_ms END) AS ttft_p95_ms,COUNT(ttft_ms) AS ttft_samples,
    COUNT(CASE WHEN measured_stream THEN 1 END) AS throughput_samples,
    SUM(CASE WHEN measured_stream THEN output_tokens-1 END)*1000.0/
      SUM(CASE WHEN measured_stream THEN duration_ms-ttft_ms END) AS output_tokens_per_second FROM ranked`;
}

function groupsQuery(dimension) {
  return `, ranked AS (SELECT CASE WHEN ${dimension}='' THEN '(unassigned)' ELSE ${dimension} END AS name,
      duration_ms,status,output_tokens FROM sample), ordered AS (
      SELECT *,ROW_NUMBER() OVER(PARTITION BY name ORDER BY duration_ms) AS rank,COUNT(*) OVER(PARTITION BY name) AS n FROM ranked)
    SELECT name,COUNT(*) AS requests,SUM(status='error') AS failed,COALESCE(SUM(output_tokens),0) AS output_tokens,
    COUNT(output_tokens) AS output_samples,MAX(CASE WHEN rank=(95*n+99)/100 THEN duration_ms END) AS latency_p95_ms FROM ordered
    GROUP BY name ORDER BY requests DESC,name LIMIT 100`;
}

export function analytics(request, env, device) {
  return report(request, env, MEMBERSHIP, device.id, false);
}

export function dashboardReport(request, env, hash) {
  return report(request, env, DASHBOARD_MEMBERSHIP, hash, true);
}

const PAGE_SIZE = 25;

function dashboardFilters(params, conditions, bindings) {
  const device = params.get("device");
  if (device) {
    conditions.push("device_id=?");
    bindings.push(label(device));
  }
  const status = params.get("status");
  if (status) {
    requireValue(STATUSES.has(status), 400, "Invalid status");
    conditions.push("status=?");
    bindings.push(status);
  }
  const search = params.get("q")?.trim();
  if (search) {
    conditions.push("instr(lower(id || char(10) || model || char(10) || pool || char(10) || resource), lower(?)) > 0");
    bindings.push(label(search));
  }
}

function logPage(params, where, bindings, order) {
  const values = [...bindings];
  if (params.has("before")) {
    const [ms, device, id, ...extra] = params.get("before").split(".");
    requireValue(/^\d{13}$/.test(ms) && [device,id].every(v => v && /^[A-Za-z0-9_-]{1,96}$/.test(v)) && !extra.length, 400, "Invalid request cursor");
    where += " AND (started_ms < ? OR (started_ms = ? AND (device_id,id) > (?,?)))";
    values.push(Number(ms), Number(ms), device, id);
  }
  return [`SELECT device_id,id,started_ms,pool,model,resource,status,http_status,duration_ms,ttft_ms,input_tokens,output_tokens,cost_usd,attempts
    ${where}${order} LIMIT ${PAGE_SIZE+1}`, ...values];
}

async function report(request, env, membership, key, web) {
  const params = new URL(request.url).searchParams;
  const hours = Number(params.get("hours") ?? 24);
  requireValue(Number.isInteger(hours) && hours >= 1 && hours <= 720, 400, "hours must be an integer from 1 to 720");
  const current = Date.now();
  const end = web && params.has("end") ? Number(params.get("end")) : current;
  requireValue(Number.isSafeInteger(end) && end <= current + 5000 && end >= current - RETENTION_MS, 400, "Invalid report time");
  const start = end - hours * 3600000, step = hours * 150000;
  const conditions = ["team_id=(" + membership + ")", "started_ms BETWEEN ? AND ?"];
  const bindings = [key, Math.max(start, current - RETENTION_MS), end];
  if (web) dashboardFilters(params, conditions, bindings);
  for (const dimension of DIMENSIONS) {
    const filter = params.get(dimension);
    if (!filter) continue;
    label(filter);
    if (filter === UNASSIGNED) conditions.push("(" + dimension + "='' OR " + dimension + "='(unassigned)')");
    else { conditions.push(dimension + "=?"); bindings.push(filter); }
  }
  const where = " FROM request_events WHERE " + conditions.join(" AND ");
  const order = " ORDER BY started_ms DESC,device_id,id";
  // The sample query excludes attempt JSON, which can be large on a busy team.
  const sample = "WITH sample AS (SELECT device_id,started_ms,pool,model,resource,status,duration_ms,ttft_ms,input_tokens,output_tokens,cost_usd,fallback,busy_skips"
    + where + order + " LIMIT " + MAX_ROWS + ")";
  // D1 can bind millisecond values as REAL. Group by an integer index and
  // include an event exactly at the report end in the final bucket.
  const seriesQuery = " SELECT MIN(23,CAST((started_ms-?)/? AS INTEGER)) AS bucket,COUNT(*) AS requests,SUM(status='error') AS failed,SUM(status='cancelled') AS cancelled,"
    + "COALESCE(SUM(output_tokens),0) AS output_tokens FROM sample GROUP BY bucket";
  const page = web ? logPage(params, where, bindings, order) : [
    "SELECT id,started_ms,pool,model,resource,status,http_status,duration_ms,ttft_ms,input_tokens,output_tokens,cost_usd,attempts"
      + where + order + " LIMIT 60", ...bindings
  ];
  const webQueries = web ? [
    db(env, sample + groupsQuery("device_id"), ...bindings),
    db(env, `SELECT d.id,d.name FROM devices d JOIN users u ON u.id=d.user_id WHERE u.team_id=(${membership})`, key)
  ] : [];
  const [member, summary, histogram, byModel, byResource, byPool, recent, overflow, devices, names] = await env.DB.batch([
    db(env, web ? `SELECT name FROM teams WHERE id=(${membership})` : membership, key),
    db(env, sample + summaryQuery(), ...bindings),
    db(env, sample + seriesQuery, ...bindings, start, step),
    ...DIMENSIONS.map(dimension => db(env, sample + groupsQuery(dimension), ...bindings)),
    db(env, ...page),
    db(env, "SELECT 1 AS more" + where + order + " LIMIT 1 OFFSET " + MAX_ROWS, ...bindings),
    ...webQueries
  ]);
  requireValue(member.results.length, 401, "Sign in again");
  const extras = {};
  if (web) {
    const labels = new Map(names.results.map(d => [d.id,d.name]));
    const nameFor = id => labels.get(id) ?? "Former device " + id.slice(0, 6);
    extras.team = member.results[0].name;
    extras.end = end;
    extras.by_device = devices.results.map(({name, ...group}) => ({ ...group, id:name, name:nameFor(name) }));
    if (recent.results.length > PAGE_SIZE) {
      recent.results.pop();
      const last = recent.results.at(-1);
      extras.next = [last.started_ms, last.device_id, last.id].join(".");
    }
    for (const event of recent.results) event.device_name = nameFor(event.device_id);
  }
  const series = Array.from({length: 24}, (_,i) => ({ start:new Date(start+i*step).toISOString(), requests:0, failed:0, cancelled:0, output_tokens:0 }));
  for (const { bucket, ...metrics } of histogram.results) Object.assign(series[bucket], metrics);
  return json({ ...extras, scope:"team", hours, summary:summary.results[0], series, by_model:byModel.results, by_resource:byResource.results,
    by_pool:byPool.results, recent: recent.results.map(({started_ms, attempts, ...event}) => ({
      ...event, role:"client", started_at: new Date(started_ms).toISOString(), attempts:JSON.parse(attempts)
    })), truncated:overflow.results.length > 0 });
}
