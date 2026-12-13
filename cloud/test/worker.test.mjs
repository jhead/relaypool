import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import { SignJWT, exportJWK, generateKeyPair } from "jose";
import worker from "../src/worker.js";
import { digest, now, validBaseURL } from "../src/common.js";

// The statements, bindings and transaction boundaries below mirror the Worker
// calls to D1. SQLite executes the production migration and all production SQL.
function database() {
  const sqlite = new DatabaseSync(":memory:");
  sqlite.exec("PRAGMA foreign_keys=ON");
  const dir = new URL("../migrations/", import.meta.url);
  for (const name of readdirSync(dir).filter(name => name.endsWith(".sql")).sort()) {
    sqlite.exec(readFileSync(new URL(name, dir), "utf8"));
  }
  function execute({ sql, args }) {
    const statement = sqlite.prepare(sql);
    const results = statement.all(...args);
    return { results, meta: { changes: sqlite.prepare("SELECT changes() AS n").get().n } };
  }
  return {
    prepare(sql) {
      return { bind(...args) {
        const bound = { sql, args };
        return { ...bound, run: async () => execute(bound), first: async () => execute(bound).results[0] };
      } };
    },
    async batch(queries) {
      sqlite.exec("BEGIN");
      try { const rows = queries.map(execute); sqlite.exec("COMMIT"); return rows; }
      catch (error) { sqlite.exec("ROLLBACK"); throw error; }
    },
    sqlite
  };
}

function setup() {
  const env = { DB: database(), PUBLIC_ORIGIN: "https://pool.test", OIDC_ISSUER: "https://" + crypto.randomUUID() + ".test/", OIDC_CLIENT_ID: "pool-client",
    OIDC_CLIENT_SECRET: "test-secret", PUBLIC_LIMIT: { limit: async () => ({ success: true }) } };
  const req = async (path, { method="GET", body, token, headers={} } = {}) => {
    if (token) headers.Authorization = "Bearer " + token;
    if (typeof body === "object") { headers["Content-Type"] = "application/json"; body = JSON.stringify(body); }
    return worker.fetch(new Request(env.PUBLIC_ORIGIN + path, { method, headers, body }), env);
  };
  const post = (path, body, token) => req(path, { method: "POST", body, token });
  return { env, req, post };
}

async function withProvider(t, context, subject, options, run) {
  const { env } = context;
  if (!context.providerKeys) {
    const keys = await generateKeyPair("RS256", { extractable: true });
    const jwk = { ...await exportJWK(keys.publicKey), kid: crypto.randomUUID(), use: "sig", alg: "RS256" };
    context.providerKeys = { keys, jwk };
  }
  const { keys, jwk } = context.providerKeys;
  let auth;
  const issuer = env.OIDC_ISSUER;
  const mock = t.mock.method(globalThis, "fetch", async (url, args) => {
    const path = new URL(url).pathname;
    if (path === "/.well-known/openid-configuration") return Response.json({ issuer,
      authorization_endpoint: issuer+"authorize", token_endpoint: issuer+"token", jwks_uri: issuer+"keys" });
    if (path === "/keys") return Response.json({ keys: [jwk] });
    assert.equal(path, "/token");
    assert.equal(args.body.get("client_secret"), env.OIDC_CLIENT_SECRET);
    assert.equal(await digest(args.body.get("code_verifier")), auth.searchParams.get("code_challenge"));
    const token = await new SignJWT({ nonce: auth.searchParams.get("nonce"), ...options.claims })
      .setProtectedHeader({ alg: "RS256", kid: jwk.kid }).setIssuer(issuer).setAudience(env.OIDC_CLIENT_ID)
      .setSubject(subject).setIssuedAt().setExpirationTime("2m").sign(keys.privateKey);
    return Response.json({ id_token: token });
  });
  try {
    return await run(login => {
      auth = new URL(login.headers.get("Location"));
      return auth;
    });
  } finally { mock.mock.restore(); }
}

async function register(t, context, subject, options = {}) {
  const { env, req, post } = context;
  const start = await (await post("/v1/enroll/start", { name: "Laptop <&>" })).json();
  assert.equal((await post("/v1/enroll/poll", { device_code: start.device_code })).status, 202);
  return withProvider(t,context,subject,options,async setAuth => {
    const confirmation = await req("/activate?code=" + start.user_code);
    assert.equal(confirmation.headers.get("referrer-policy"), "strict-origin");
    assert.ok(confirmation.headers.get("content-security-policy").includes("form-action 'self' " + new URL(env.OIDC_ISSUER).origin));
    assert.match(await confirmation.text(), /Laptop &lt;&amp;&gt;/);
    assert.equal((await req("/activate", { method: "POST", body: "code=" + start.user_code })).status, 403);
    for (const origin of ["null", "https://unrelated.example"]) {
      assert.equal((await req("/activate", { method: "POST", headers: { Origin: origin }, body: "code=" + start.user_code })).status, 403);
    }
    const login = await req("/activate", { method: "POST", headers: { Origin: env.PUBLIC_ORIGIN }, body: "code="+start.user_code });
    assert.equal(login.status, 303);
    const auth = setAuth(login);
    assert.equal(auth.searchParams.get("code_challenge_method"), "S256");
    const callback = "/auth/callback?state="+auth.searchParams.get("state")+"&code=test-authorization";
    const headers = { Cookie: login.headers.get("Set-Cookie").split(";")[0] };
    assert.equal((await req(callback)).status, 400);
    const approval = await req(callback, { headers });
    assert.equal(approval.status, options.approvalStatus ?? 200);
    assert.equal((await req(callback, { headers })).status, 400);
    const result = await post("/v1/enroll/poll", { device_code: start.device_code });
    if (approval.status !== 200) { assert.equal(result.status, 202); return; }
    assert.equal(result.status, 200);
    const device = await result.json();
    assert.deepEqual(await (await post("/v1/enroll/poll", { device_code: start.device_code })).json(), device);
    return { ...device, device_code: start.device_code };
  });
}

const resource = id => ({ id, name: "MacBook Pro", kind: "llama.cpp", model: "local-model", base_url: "http://example.ts.net/peer/"+id+"/v1" });

test("OIDC enrollment, membership changes and resource tickets", async t => {
  const context = setup(), { env, req, post } = context;
  const a = await register(t, context, "alice"), b = await register(t, context, "bob");
  const snapshots = token => req("/v1/snapshot", { token }).then(r => r.json());
  const access = (device, id, ticket) => post("/v1/access", { resource_id:id, token:ticket }, device);
  await post("/v1/heartbeat", { resources:[resource("mac")] }, a.token);
  await post("/v1/heartbeat", { resources:[resource("desktop")] }, b.token);
  const first = await snapshots(a.token);
  assert.deepEqual(first.resources.map(r=>r.id), ["mac"]);
  assert.deepEqual(first.stats, { devices:2, resources:2 });
  assert.equal(first.devices.length, 1);
  assert.equal((await access(a.token, "mac", first.resources[0].token)).status, 200);
  assert.equal((await req("/v1/snapshot", { token:first.resources[0].token })).status, 401);
  assert.equal((await access(b.token, "desktop", first.resources[0].token)).status, 403);
  assert.equal((await req("/v1/devices/"+b.device_id, { method:"DELETE", token:a.token })).status, 404);

  // A conflicting registration rolls back the entire replacement heartbeat.
  assert.equal((await post("/v1/heartbeat", { resources:[resource("mac")] }, b.token)).status, 409);
  assert.deepEqual((await snapshots(b.token)).resources.map(r=>r.id), ["desktop"]);

  const b2 = await register(t, context, "bob");
  assert.equal((await snapshots(b2.token)).team.id, (await snapshots(b.token)).team.id);
  assert.equal((await snapshots(b2.token)).devices.length, 2);
  const oldTicket = (await snapshots(b.token)).resources[0].token;
  const invite = await (await post("/v1/invites", {}, a.token)).json();
  assert.equal((await post("/v1/invites/join", { code:invite.code }, b.token)).status, 200);
  assert.equal((await post("/v1/invites/join", { code:invite.code }, b.token)).status, 404);
  assert.equal((await access(b.token, "desktop", oldTicket)).status, 403);
  const shared = await snapshots(a.token);
  assert.equal(shared.team.id, (await snapshots(b.token)).team.id);
  assert.deepEqual(shared.resources.map(r=>r.id), ["desktop","mac"]);
  assert.equal(shared.team.id, (await snapshots(b2.token)).team.id);
  const ticket = shared.resources[0].token;
  assert.equal((await access(b.token, "desktop", ticket)).status, 200);
  assert.equal((await access(b.token, "mac", ticket)).status, 403);
  env.DB.sqlite.prepare("UPDATE devices SET last_seen=? WHERE id=?").run(now()-100, b.device_id);
  const offline = await snapshots(a.token);
  assert.equal(offline.resources[0].online,false);
  assert.equal(offline.resources[0].token,"");
  assert.deepEqual(offline.stats,{devices:1,resources:1});
  assert.equal((await access(b.token, "desktop", ticket)).status,403);
  await post("/v1/heartbeat", { resources:[resource("desktop")] }, b.token);

  // Move the requester away while its ticket still has time left.
  const c = await register(t, context, "charlie");
  const otherInvite = await (await post("/v1/invites", {}, c.token)).json();
  assert.equal((await post("/v1/invites/join", { code:otherInvite.code }, a.token)).status,200);
  assert.equal((await access(b.token, "desktop", ticket)).status,403);
  assert.deepEqual((await snapshots(a.token)).resources.map(r=>r.id),["mac"]);
  const selfTicket = (await snapshots(b.token)).resources[0].token;
  assert.equal((await access(b.token,"desktop",selfTicket)).status,200);
  assert.equal((await req("/v1/devices/"+b.device_id, { method:"DELETE", token:b2.token })).status,200);
  assert.equal((await req("/v1/snapshot", { token:b.token })).status,401);
  assert.equal((await post("/v1/enroll/poll", { device_code:b.device_code })).status,410);
  assert.equal((await post("/v1/access",{resource_id:"desktop",token:selfTicket},b.token)).status,401);
});

test("invalid nonce blocks enrollment", async t => {
  await register(t, setup(), "alice", { claims:{nonce:"another-flow"}, approvalStatus:401 });
});

test("public checks, expiry and scheduled cleanup", async () => {
  const { req, post, env } = setup();
  assert.equal((await req("/v1/snapshot")).status,401);
  assert.equal((await post("/v1/enroll/start", { name:"" })).status,400);
  assert.equal((await post("/v1/enroll/start", { name:"a".repeat(262145) })).status,413);
  const start = await (await post("/v1/enroll/start",{ name:"WSL" })).json();
  env.DB.sqlite.exec("UPDATE enrollments SET expires=0");
  assert.equal((await post("/v1/enroll/poll",{ device_code:start.device_code })).status,410);
  await worker.scheduled(null,env);
  assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS n FROM enrollments").get().n,0);
  env.PUBLIC_LIMIT = { limit:async()=>({success:false}) };
  assert.equal((await post("/v1/enroll/start",{name:"WSL"})).status,429);
});

test("advertisement URLs permit tailnet HTTP or HTTPS; loopback requires local development", () => {
  const origin = "https://pool.test";
  for (const url of ["http://100.64.8.2/v1","http://[fd7a:115c:a1e0::1]/v1","https://example.org/peer/my-model/v1","http://abc.tailnet.ts.net/v1"]) assert.ok(validBaseURL(url,origin));
  for (const url of ["http://example.org/v1","http://100.64.bad.host/v1","http://100.128.0.1/v1","https://localhost/v1","ftp://abc.ts.net/v1","https://secret@host/v1","https://host/v1?token=secret"]) assert.equal(validBaseURL(url,origin),false,url);
  assert.ok(validBaseURL("http://127.0.0.1:9900/peer/one/v1","http://localhost:8787"));
});


test("capacity heartbeats preserve old clients and report current activity", async t => {
  const context = setup();
  const { req, post } = context;
  const { token } = await register(t, context, "worker");
  const publish = (fields = {}) => post("/v1/heartbeat", { resources: [{ ...resource("gpu"), ...fields }] }, token);
  const readResource = async () => (await (await req("/v1/snapshot", { token })).json()).resources[0];

  assert.equal((await publish()).status, 200);
  const legacy = await readResource();
  assert.equal(legacy.max_concurrent, 1);
  assert.equal(legacy.in_flight, 0);
  assert.ok(legacy.sampled_at > 0);

  assert.equal((await publish({ max_concurrent: 8, in_flight: 5 })).status, 200);
  for (const fields of [{ max_concurrent: null }, { max_concurrent: 0 }, { max_concurrent: 1025 },
    { max_concurrent: 2.5 }, { in_flight: -1 }, { in_flight: "1" }, { in_flight: 1025 }]) {
    assert.equal((await publish(fields)).status, 400);
  }
  const active = await readResource();
  assert.equal(active.max_concurrent, 8);
  assert.equal(active.in_flight, 5);

  // Lowering a limit allows existing streams to drain on the contributor.
  assert.equal((await publish({ max_concurrent: 2, in_flight: 5 })).status, 200);
  const draining = await readResource();
  assert.equal(draining.max_concurrent, 2);
  assert.equal(draining.in_flight, 5);
  assert.equal((await post("/v1/access", { resource_id: "gpu", token: draining.token }, token)).status, 200);
  assert.equal((await publish({ max_concurrent: 2, in_flight: 0 })).status, 200);
  assert.equal((await readResource()).in_flight, 0);
});

test("team reporting is idempotent, private, filtered and content-free", async t => {
  const context = setup(), { req, post, env } = context;
  const alice = await register(t, context, "alice"), bob = await register(t, context, "bob");
  const team = async token => (await (await req("/v1/snapshot", { token })).json()).team.id;
  const teamA = await team(alice.token), teamB = await team(bob.token);
  const ingest = (token, team_id, events) => post("/v1/telemetry", { team_id, events }, token);
  const report = async (token, filter = "") => {
    const r = await req("/v1/analytics?hours=24" + filter, { token });
    assert.equal(r.status, 200);
    return r.json();
  };
  const started = offset => new Date(Date.now()-offset).toISOString();
  const success = { id:"one", started_at:started(150*60000), role:"client", pool:"research", model:"fast", resource:"RTX",
    status:"success", http_status:200, duration_ms:100, ttft_ms:25, input_tokens:10, output_tokens:6, cost_usd:0.02,
    prompt:"do-not-store", attempts:[
      { resource:"Mac", model:"fast", status:429, reason:"capacity", duration_ms:2, error:"do-not-store" },
      { resource:"RTX", model:"fast", status:200, reason:"completed", duration_ms:98 }] };
  const failed = { ...success, id:"two", started_at:started(135*60000), status:"error", http_status:503, duration_ms:300,
    ttft_ms:null, input_tokens:null, output_tokens:null, cost_usd:null, resource:"", attempts:[] };
  const cancelled = { ...failed, id:"three", started_at:started(500), status:"cancelled", resource:"Mac", model:"slow",
    pool:"other", duration_ms:200, ttft_ms:50, http_status:499, input_tokens:null, output_tokens:0, cost_usd:0 };

  assert.equal((await req("/v1/analytics")).status,401);
  assert.equal((await ingest(bob.token,teamA,[success])).status,403);
  for (const event of [{...success, role:"contributor"}, {...success, attempts:[{...success.attempts[0],reason:"arbitrary provider message"}]},
    {...success, started_at:started(31*86400000)}, {...success,input_tokens:-1}]) {
    assert.equal((await ingest(alice.token,teamA,[event])).status,400);
  }
  assert.equal((await ingest(alice.token,teamA,Array(51).fill(success))).status,400);
  assert.equal((await (await ingest(alice.token,teamA,[success,failed,cancelled])).json()).inserted,3);
  assert.equal((await (await ingest(alice.token,teamA,[{...success, duration_ms:999}])).json()).inserted,0);
  const all = await report(alice.token);
  assert.equal(all.scope,"team");
  assert.deepEqual(all.summary, { requests:3,succeeded:1,failed:1,cancelled:1,fallback_requests:1,busy_skips:1,input_tokens:10,output_tokens:6,
    usage_samples:2,input_samples:1,output_samples:2,cost_usd:0.02,cost_samples:2,latency_p50_ms:200,latency_p95_ms:300,ttft_p50_ms:25,ttft_p95_ms:50,ttft_samples:2,throughput_samples:1,output_tokens_per_second:5000/75 });
  assert.equal(all.series.length,24);
  assert.equal(all.series.reduce((n,b)=>n+b.requests,0),3);
  assert.equal(all.series[21].requests,2);
  assert.equal(all.series[21].failed,1);
  assert.equal(all.series[21].output_tokens,6);
  assert.equal(all.series[23].requests,1);
  assert.equal(all.by_model[0].name,"fast");
  assert.equal(all.by_model[0].latency_p95_ms,300);
  assert.equal(all.by_model.find(group => group.name === "slow").output_samples,1);
  assert.equal(all.by_resource.find(group => group.name === "(unassigned)").output_samples,0);
  assert.equal(all.by_pool.find(group => group.name === "other").output_samples,1);
  assert.equal(all.recent[0].id,"three");
  assert.equal(all.recent[2].attempts[0].reason,"capacity");
  assert.ok(!JSON.stringify(all).includes("do-not-store"));
  assert.ok(!JSON.stringify(env.DB.sqlite.prepare("SELECT * FROM request_events").all()).includes("do-not-store"));
  assert.equal((await report(alice.token,"&model=fast&pool=research&resource=RTX")).summary.requests,1);
  assert.equal((await report(alice.token,"&resource=(unassigned)")).summary.failed,1);
  const isolated = await report(bob.token);
  assert.equal(isolated.summary.requests,0);
  assert.equal(isolated.summary.input_samples,0);
  assert.equal(isolated.summary.output_samples,0);
  assert.equal(isolated.summary.latency_p50_ms,null);
  assert.equal(isolated.summary.ttft_p95_ms,null);
  assert.equal(isolated.summary.output_tokens_per_second,null);
  assert.equal(isolated.summary.throughput_samples,0);
  assert.deepEqual(isolated.recent,[]);

  const bobInvite = await (await post("/v1/invites",{},bob.token)).json();
  assert.equal((await post("/v1/invites/join",{code:bobInvite.code},alice.token)).status,200);
  assert.equal((await ingest(alice.token,teamA,[success])).status,403);
  assert.equal((await report(alice.token)).summary.requests,0);
  assert.equal((await (await ingest(alice.token,teamB,[success])).json()).inserted,1);
  assert.equal((await report(bob.token)).summary.requests,1);
  const slower = { ...success, id:"four", duration_ms:500, ttft_ms:100, output_tokens:9 };
  assert.equal((await ingest(alice.token,teamB,[slower])).status,200);
  const measured = (await report(bob.token)).summary;
  assert.equal(measured.throughput_samples,2);
  assert.equal(measured.output_tokens_per_second,(5+8)*1000/(75+400));
  env.DB.sqlite.exec("UPDATE request_events SET started_ms=0");
  await worker.scheduled(null, env);
  assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS n FROM request_events").get().n,0);
});

test("reports cap the aggregate sample and preserve the newest filtered events", async t => {
  const context = setup(), { req, env } = context;
  const viewer = await register(t,context,"viewer");
  const {team} = await (await req("/v1/snapshot",{token:viewer.token})).json();
  const time = Date.now()-20000;
  env.DB.sqlite.prepare(`WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<10000)
    INSERT INTO request_events(team_id,device_id,id,started_ms,pool,model,resource,status,http_status,duration_ms,fallback,busy_skips,attempts)
    SELECT ?,?,'r'||i,?+i,'p','m','r','success',200,i,0,0,'[]' FROM n`).run(team.id,viewer.device_id,time);
  const r = await (await req("/v1/analytics",{token:viewer.token})).json();
  assert.equal(r.truncated,true);
  assert.equal(r.summary.requests,10000);
  assert.equal(r.summary.latency_p50_ms,5000);
  assert.equal(r.summary.latency_p95_ms,9500);
  assert.equal(r.recent.length,60);
  assert.equal(r.recent[0].id,"r10000");
});

test("multi-model discovery keeps each physical resource and ticket singular", async t => {
  const context = setup(), { req, post } = context;
  const { token } = await register(t,context,"catalog");
  const gpu = resource("gpu");
  const heartbeat = resources => post("/v1/heartbeat",{ resources },token);
  const snapshot = async () => (await req("/v1/snapshot",{ token })).json();
  assert.equal((await heartbeat([gpu])).status,200);
  const legacy = await snapshot();
  assert.deepEqual(legacy.resources[0].models,[gpu.model]);

  const models = ["Lab/Qwen3:free",gpu.model,"lab/qwen3:free"];
  assert.equal((await heartbeat([{ ...gpu, models, max_concurrent:4, in_flight:2 }])).status,200);
  const multiple = await snapshot();
  assert.deepEqual(multiple.stats,{ devices:1, resources:1 });
  assert.equal(multiple.resources.length,1);
  const [peer] = multiple.resources;
  assert.equal(peer.model,gpu.model);
  assert.deepEqual(peer.models,models);
  assert.equal(peer.max_concurrent,4);
  assert.equal(peer.in_flight,2);
  assert.equal((await post("/v1/access",{ resource_id:gpu.id, token:peer.token },token)).status,200);

  for (const invalid of [null,[],[gpu.model,gpu.model],["unknown"],[gpu.model,""],Array(257).fill(gpu.model),[gpu.model,"x".repeat(257)],[gpu.model,42]]) {
    assert.equal((await heartbeat([{...gpu,models:invalid}])).status,400);
  }
  assert.deepEqual((await snapshot()).resources[0].models,models);
  // A legacy contributor can replace a previous multi-model advertisement.
  assert.equal((await heartbeat([gpu])).status,200);
  assert.deepEqual((await snapshot()).resources[0].models,[gpu.model]);

  const catalog = Array.from({length:256}, (_,i) => "catalog/"+String(i).padStart(3,"0")+"/"+ "m".repeat(239));
  const backends = Array.from({length:5},(_,i)=>({...resource("device-"+i), model:catalog[0], models:catalog }));
  assert.ok(Buffer.byteLength(JSON.stringify({resources:backends}))>256*1024);
  assert.equal((await heartbeat(backends)).status,200);
  const large = await snapshot();
  assert.equal(large.stats.resources,5);
  assert.deepEqual(large.resources[4].models,catalog);
});

test("configured relays survive lost availability and authorize only fresh healthy advertisements", async t => {
  const context = setup(), { req, post, env } = context;
  const host = await register(t, context, "host"), viewer = await register(t, context, "teammate");
  const outsider = await register(t, context, "another-team");
  const invite = await (await post("/v1/invites", {}, host.token)).json();
  assert.equal((await post("/v1/invites/join", { code:invite.code }, viewer.token)).status, 200);
  const send = (resources, configured_resources) => post("/v1/heartbeat", { resources, configured_resources }, host.token);
  const read = async (token = viewer.token) => (await req("/v1/snapshot", { token })).json();
  const gpu = { ...resource("gpu"), model:"one", models:["one","two"], max_concurrent:4, api_key:"fixture-only-secret" };
  const healthy = { ...gpu, model:"two", models:["two"], in_flight:1 };
  const fallback = { ...resource("fallback"), kind:"openrouter", model:"org/model" };
  assert.equal((await send([healthy], [gpu, fallback])).status, 200);
  let snap = await read();
  assert.equal(snap.stats.resources, 1);
  let peer = snap.resources.find(row => row.id === "gpu");
  const checkAccess = token => post("/v1/access", { resource_id:"gpu", token }, host.token);
  const ticket = peer.token;
  assert.equal((await checkAccess(ticket)).status, 200);
  assert.equal(peer.model, "two");
  assert.deepEqual(peer.models, ["two"]);
  assert.deepEqual(peer.configured_models, ["one","two"]);
  assert.equal(peer.in_flight, 1);
  const offline = snap.resources.find(row => row.id === "fallback");
  assert.equal(offline.online, false);
  assert.equal(offline.token, "");
  assert.equal(offline.base_url, fallback.base_url);
  assert.deepEqual(offline.configured_models, [fallback.model]);
  assert.deepEqual((await read(outsider.token)).resources, []);
  assert.ok(!JSON.stringify(snap).includes("fixture-only-secret"));
  assert.ok(!JSON.stringify(env.DB.sqlite.prepare("SELECT * FROM resources").all()).includes("fixture-only-secret"));

  // Invalid or conflicting full lists leave the previous inventory and ticket usable.
  for (const configured of [null, [], [gpu,gpu], [{...gpu, base_url:resource("wrong").base_url}],
    [{...gpu, kind:"another-kind"}], [{...gpu, model:"one", models:["one"]}]]) {
    assert.equal((await send([healthy], configured)).status, 400);
  }
  assert.equal((await checkAccess(ticket)).status, 200);

  // Abrupt disconnect keeps the entire selected catalog, even when the last live sample was partial.
  env.DB.sqlite.prepare("UPDATE devices SET last_seen=0 WHERE id=?").run(host.device_id);
  snap = await read();
  peer = snap.resources.find(row => row.id === "gpu");
  assert.equal(peer.online, false);
  assert.equal(peer.token, "");
  assert.equal(peer.model, "one");
  assert.deepEqual(peer.models, gpu.models);
  assert.equal(snap.stats.resources, 0);
  assert.equal((await checkAccess(ticket)).status, 403);

  // A fresh heartbeat declaring every resource unavailable covers a graceful stop, pause or failed health check.
  assert.equal((await send([], [gpu,fallback])).status, 200);
  snap = await read();
  assert.equal(snap.stats.devices, 1);
  assert.equal(snap.stats.resources, 0);
  assert.equal(snap.resources.length, 2);
  assert.ok(snap.resources.every(row => !row.online && !row.token));
  assert.equal((await checkAccess(ticket)).status, 403);

  // Removing a configured relay, unsharing all relays, and downgrading to a legacy sender each replace inventory.
  assert.equal((await send([healthy], [gpu])).status, 200);
  assert.deepEqual((await read()).resources.map(row => row.id), ["gpu"]);
  assert.equal((await send([], [])).status, 200);
  assert.deepEqual((await read()).resources, []);
  assert.equal((await send([], [gpu,fallback])).status, 200);
  assert.equal((await send([healthy])).status, 200);
  snap = await read();
  assert.deepEqual(snap.resources.map(row => row.id), ["gpu"]);
  assert.deepEqual(snap.resources[0].configured_models, ["two"]);
  assert.equal((await send([])).status, 200);
  assert.deepEqual((await read()).resources, []);

  assert.equal((await send([], [gpu])).status, 200);
  assert.equal((await req("/v1/devices/" + host.device_id, {method:"DELETE", token:host.token})).status, 200);
  assert.deepEqual((await read()).resources, []);
});

test("private peer support requires a current contributor capability", async t => {
  const context = setup(), {req,post} = context;
  const {token} = await register(t,context,"private-host");
  const gpu = {...resource("gpu"), kind:"llama"};
  const send = (resources,configured_resources) => post("/v1/heartbeat",{resources,configured_resources},token);
  const peer = async () => (await (await req("/v1/snapshot",{token})).json()).resources[0];
  assert.equal((await send([gpu])).status,200);
  assert.equal((await peer()).private_peer,false);
  const capable = {...gpu,private_peer:true};
  assert.equal((await send([capable],[capable])).status,200);
  assert.equal((await peer()).private_peer,true);
  assert.equal((await send([gpu],[capable])).status,200);
  assert.equal((await peer()).private_peer,false);
  assert.equal((await send([{...capable,kind:"openrouter"}])).status,400);
  assert.equal((await send([{...gpu,private_peer:"true"}])).status,400);
  assert.equal((await send([], [capable])).status,200);
  assert.equal((await peer()).online,false);
  assert.equal((await peer()).private_peer,true);
});

test("dashboard OIDC sessions scope reports, attempts and cursors to the active team", async t => {
  const context = setup(), { env, req, post } = context;
  const alice = await register(t, context, "dashboard-owner");
  const laptop = await register(t, context, "dashboard-owner");
  const other = await register(t, context, "other-team");
  const countDevices = () => env.DB.sqlite.prepare("SELECT COUNT(*) AS n FROM devices").get().n;
  const getTeam = async token => (await (await req("/v1/snapshot", {token})).json()).team;
  const team = await getTeam(alice.token);
  const started = new Date(Date.now()-600000).toISOString();
  async function upload(device, n, model) {
    const events = Array.from({length:n}, (_,i) => ({
      id:"req-"+i, started_at:started, role:"client", model, pool:"daily", resource:"WSL", status:i?"success":"error",
      http_status:i?200:503, duration_ms:230, attempts:[{resource:"WSL",model,status:i?200:503,reason:i?"completed":"unavailable",duration_ms:200}]
    }));
    const response = await post("/v1/telemetry",{team_id:(await getTeam(device.token)).id,events},device.token);
    assert.equal(response.status,200);
  }
  await upload(alice,24,"alpha");
  await upload(laptop,10,"beta");
  await upload(other,4,"other-team-secret");

  assert.equal((await req("/dashboard")).status,303);
  assert.equal((await req("/dashboard/report",{token:alice.token})).status,401);
  const signIn = () => withProvider(t,context,"dashboard-owner",{},async setAuth => {
    const login = await req("/dashboard/login");
    const auth = setAuth(login);
    assert.equal(auth.searchParams.get("redirect_uri"),env.PUBLIC_ORIGIN+"/auth/callback");
    const url = "/auth/callback?state="+auth.searchParams.get("state")+"&code=dashboard";
    const headers = {Cookie:login.headers.get("set-cookie").split(";")[0]};
    assert.equal((await req(url)).status,400);
    const response = await req(url,{headers});
    assert.equal(response.status,303);
    assert.equal(response.headers.get("location"),"/dashboard");
    assert.equal((await req(url,{headers})).status,400);
    const cookie = response.headers.get("set-cookie");
    assert.match(cookie,/^__Host-rp_dashboard=.+Secure; HttpOnly; SameSite=Lax/);
    return {Cookie:cookie.split(";")[0]};
  });
  const headers = await signIn();
  assert.equal(countDevices(),3);
  const page = await req("/dashboard",{headers});
  assert.equal(page.status,200);
  assert.match(page.headers.get("cache-control"),/no-store/);
  assert.match(page.headers.get("content-security-policy"),/script-src 'nonce-/);
  assert.equal((await req("/v1/snapshot",{headers})).status,401);

  const report = async params => {
    const response = await req("/dashboard/report?"+new URLSearchParams(params),{headers});
    assert.equal(response.status,200);
    const body = await response.json();
    assert.ok(!JSON.stringify(body).includes("other-team-secret"));
    return body;
  };
  const first = await report({team_id:(await getTeam(other.token)).id});
  assert.equal(first.team,team.name);
  assert.equal(first.summary.requests,34);
  assert.equal(first.by_device.length,2);
  assert.equal(first.recent.length,25);
  assert.equal(first.recent[0].device_name,"Laptop <&>");
  assert.equal(first.recent[0].attempts[0].reason,"unavailable");
  const second = await report({before:first.next,end:first.end});
  assert.equal(second.next,undefined);
  assert.equal(new Set([...first.recent,...second.recent].map(e=>e.device_id+":"+e.id)).size,34);
  assert.equal((await report({device:other.device_id})).summary.requests,0);
  assert.equal((await report({device:laptop.device_id})).summary.requests,10);
  assert.equal((await report({q:"BETA",status:"error"})).summary.requests,1);
  assert.equal((await req("/dashboard/report?before=invalid",{headers})).status,400);
  const logout = h => req("/dashboard/logout",{method:"POST",headers:h});
  assert.equal((await logout(headers)).status,403);
  const fresh = await signIn();
  assert.equal((await logout({...headers,Origin:env.PUBLIC_ORIGIN})).status,303);
  assert.equal((await req("/dashboard/report",{headers})).status,401);
  const invite = await (await post("/v1/invites",{},other.token)).json();
  assert.equal((await post("/v1/invites/join",invite,alice.token)).status,200);
  assert.equal((await req("/dashboard/report",{headers:fresh})).status,401);
  const expired = await signIn();
  env.DB.sqlite.exec("UPDATE dashboard_sessions SET expires=0");
  assert.equal((await req("/dashboard/report",{headers:expired})).status,401);
  await worker.scheduled(null,env);
  assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS n FROM dashboard_sessions").get().n,0);
});
