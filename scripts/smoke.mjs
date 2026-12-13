// Runs two real agents and a local Workers/D1 runtime. All state and credentials are temporary.
import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, randomUUID, sign } from "node:crypto";
import { once } from "node:events";
import { mkdtemp, mkdir, readFile, readdir, writeFile, rm } from "node:fs/promises";
import http from "node:http";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { spawn, execFile, execFileSync } from "node:child_process";
import { promisify } from "node:util";
import { fileURLToPath } from "node:url";
import { setTimeout as delay } from "node:timers/promises";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const require = createRequire(path.join(root, "cloud/package.json"));
const { Miniflare } = require("miniflare");
const esbuild = require("esbuild");
const scratch = await mkdtemp(path.join(tmpdir(), "relaypool-smoke-"));
const children = new Set();
const servers = [];
let mf;
let releaseStreams;
const streamGate = new Promise(resolve => { releaseStreams = resolve; });
async function listen(server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  return server.address().port;
}
async function freePort() {
  const server = http.createServer();
  const port = await listen(server);
  await new Promise(resolve => server.close(resolve));
  return port;
}
async function backend(name, models = [name]) {
  const server = http.createServer(async (req, res) => {
    if (req.url === "/v1/models") {
      res.setHeader("content-type", "application/json");
      return res.end(JSON.stringify({object:"list", data:models.map(id=>({id,object:"model"}))}));
    }
    if (req.url !== "/v1/chat/completions") {
      res.writeHead(404); return res.end();
    }
    let body = "";
    for await (const chunk of req) body += chunk;
    const data = JSON.parse(body);
    if (!models.includes(data.model)) { res.writeHead(400); return res.end("wrong model"); }
    if (data.stream) {
      res.setHeader("content-type", "text/event-stream");
      if (data.reasoning_effort) {
        res.write('data: ' + JSON.stringify({choices:[{delta:{reasoning_content:data.reasoning_effort}}]}) + '\n\n');
        return res.end("data: [DONE]\n\n");
      }
      res.write('data: ' + JSON.stringify({choices:[{delta:{content:data.model}}]}) + '\n\n');
      if (data.messages.some(m => m.content === "hold the stream")) await streamGate;
      await delay(20);
      res.write('data: ' + JSON.stringify({choices:[],usage:{prompt_tokens:5,completion_tokens:4}}) + '\n\n');
      return res.end("data: [DONE]\n\n");
    }
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({choices:[{message:{role:"assistant",content:data.model,reasoning_content:data.reasoning_effort}}],usage:{prompt_tokens:5,completion_tokens:4}}));
  });
  servers.push(server);
  return "http://127.0.0.1:" + await listen(server) + "/v1";
}
async function waitFor(description, fn, timeout = 65000) {
  const until = Date.now() + timeout;
  let last;
  while (Date.now() < until) {
    try {
      const value = await fn();
      if (value) return value;
    } catch (error) { last = error; }
    await delay(250);
  }
  throw new Error("Timed out waiting for " + description, {cause:last});
}
async function stop(child) {
  if (child.exitCode !== null || child.signalCode !== null) return;
  const closed = once(child, "close");
  child.kill("SIGTERM");
  await closed;
}
const auth = token => ({ Authorization:"Bearer " + token });
const local = port => "http://127.0.0.1:" + port;
async function send(url, body, headers) {
  return fetch(url, { method:"POST", headers:{"Content-Type":"application/json", ...headers}, body:JSON.stringify(body), signal:AbortSignal.timeout(20000) });
}
async function snapshot(url, token) {
  const response = await fetch(url + "/v1/snapshot", {headers:auth(token)});
  assert.equal(response.status, 200);
  return response.json();
}
async function main() {
  const binary = path.join(scratch, "relaypool");
  execFileSync("go", ["build", "-o", binary, "."], {cwd:path.join(root, "agent"), stdio:"inherit"});
  const built = await esbuild.build({
    entryPoints:[path.join(root, "cloud/src/worker.js")], bundle:true,
    write:false, format:"esm", platform:"browser", nodePaths:require.resolve.paths("jose"),
  });
  const origin = local(await freePort());
  // The external IdP is the only simulated part of enrollment. The Worker
  // still performs discovery, validates a real signature, and checks PKCE.
  const issuer = "https://identity.example/";
  const codes = new Map();
  const {publicKey, privateKey} = generateKeyPairSync("rsa", {modulusLength:2048});
  const jwk = {...publicKey.export({format:"jwk"}), kid:"smoke", alg:"RS256", use:"sig"};
  const clientId = "local-test";
  const secret = randomUUID();
  const encode = obj => Buffer.from(JSON.stringify(obj)).toString("base64url");
  async function identityService(req) {
    const url = new URL(req.url);
    assert.equal(url.origin + "/", issuer);
    if (url.pathname === "/.well-known/openid-configuration") return Response.json({
      issuer, authorization_endpoint:issuer+"authorize",token_endpoint:issuer+"token",jwks_uri:issuer+"keys",
    });
    if (url.pathname === "/keys") return Response.json({keys:[jwk]});
    assert.equal(url.pathname, "/token");
    const body = new URLSearchParams(await req.text());
    const issued = codes.get(body.get("code"));
    assert.ok(issued);
    codes.delete(body.get("code"));
    assert.equal(body.get("client_id"), clientId);
    assert.equal(body.get("client_secret"), secret);
    assert.equal(body.get("redirect_uri"), origin+"/auth/callback");
    const challenge = createHash("sha256").update(body.get("code_verifier")).digest("base64url");
    assert.equal(challenge,issued.challenge);
    const now = Math.floor(Date.now()/1000);
    const claims = {iss:issuer,sub:issued.subject,nonce:issued.nonce,aud:clientId,iat:now,exp:now+120};
    const payload = encode({alg:"RS256",kid:"smoke"}) + "." + encode(claims);
    return Response.json({id_token:payload + "." + sign("RSA-SHA256", Buffer.from(payload), privateKey).toString("base64url")});
  }
  mf = new Miniflare({
    modules:true, script:built.outputFiles[0].text, compatibilityDate:"2026-02-01",
    host:"127.0.0.1", port:Number(new URL(origin).port), d1Databases:["DB"],
    ratelimits:{PUBLIC_LIMIT:{simple:{limit:60,period:60}}},
    outboundService:identityService,
    bindings:{PUBLIC_ORIGIN:origin,OIDC_CLIENT_ID:clientId,OIDC_CLIENT_SECRET:secret,OIDC_ISSUER:issuer},
  });
  await mf.ready;
  const db = await mf.getD1Database("DB");
  const migrations = path.join(root,"cloud/migrations");
  for (const file of (await readdir(migrations)).filter(f => f.endsWith(".sql")).sort()) {
    const sql = (await readFile(path.join(migrations,file),"utf8")).replace(/^\s*--.*$/gm,"");
    for (const statement of sql.split(";").filter(s => s.trim())) await db.prepare(statement).run();
  }
  async function completeLogin(approval, subject) {
    assert.equal(approval.status,303,await approval.text());
    const login = new URL(approval.headers.get("location"));
    assert.equal(login.origin+"/",issuer);
    assert.equal(login.searchParams.get("code_challenge_method"),"S256");
    const code = randomUUID();
    codes.set(code,{subject,challenge:login.searchParams.get("code_challenge"),nonce:login.searchParams.get("nonce")});
    const callback = new URL(login.searchParams.get("redirect_uri"));
    callback.search = new URLSearchParams({code,state:login.searchParams.get("state")});
    const cookie = approval.headers.get("set-cookie").split(";")[0];
    return fetch(callback,{headers:{Cookie:cookie},redirect:"manual"});
  }
  async function register(label, subject) {
    const launch = await send(origin+"/v1/enroll/start",{name:label});
    assert.equal(launch.status,200);
    const enrollment = await launch.json();
    const pending = await send(origin+"/v1/enroll/poll",{device_code:enrollment.device_code});
    assert.equal(pending.status,202);
    const approval = await fetch(origin+"/activate", {method:"POST",headers:{Origin:origin},
      body:new URLSearchParams({code:enrollment.user_code}),redirect:"manual"});
    const completed = await completeLogin(approval, subject);
    assert.equal(completed.status,200,await completed.text());
    const poll = await send(origin+"/v1/enroll/poll",{device_code:enrollment.device_code});
    assert.equal(poll.status,200);
    return (await poll.json()).token;
  }
  const excluded = await register("Separate team", "private");
  const remoteID = randomUUID(), localID = randomUUID(), openRouterID = randomUUID();
  const peerPort = await freePort();
  async function start(label, model, id, contribute) {
    const token = await register(label, "lab");
    const dir = path.join(scratch, label);
    await mkdir(dir, {mode:0o700});
    const port = await freePort();
    const config = {device_name:label, control_url:origin, contribute, share_analytics:true,
      peer_listen:"127.0.0.1:" + peerPort, advertise_url:local(peerPort),
      resources:[{id,name:label,kind:"openai",base_url:await backend(model,contribute?[model,"qwen/secondary:chat","hidden-model"]:[model]),model,models:contribute?[model,"qwen/secondary:chat"]:[model],api_key_env:"",rpm:0,monthly_usd:0,max_concurrent:contribute?2:1}],
      pools:contribute ? [] : [{name:"desk-first",members:[remoteID,id]},{name:"desktop-only",members:[remoteID]}]};
    // A configured but unavailable paid backend must remain visible to a new teammate.
    // An explicitly empty key prevents provider traffic during this fixture.
    if (contribute && id === remoteID) config.resources.push({
      id:openRouterID, name:"OpenRouter fallback", kind:"openrouter", base_url:"https://openrouter.ai/api/v1",
      model:"test/offline", api_key_env:"RELAYPOOL_SMOKE_OFFLINE_KEY", rpm:1, monthly_usd:1, max_concurrent:1
    });
    await writeFile(path.join(dir,"config.json"), JSON.stringify(config));
    await writeFile(path.join(dir,"identity.json"), JSON.stringify({url:origin,token}),{mode:0o600});
    const child = spawn(binary, ["serve"], {env:{...process.env,RELAYPOOL_SMOKE_OFFLINE_KEY:"",RELAYPOOL_HOME:dir,RELAYPOOL_LISTEN:"127.0.0.1:" + port},stdio:["ignore","ignore","inherit"]});
    children.add(child);
    const admin = await waitFor("agent startup", async () => (await readFile(path.join(dir, "admin.token"),"utf8")).trim());
    return {base:local(port),token,admin,child,dir};
  }
  const desk = await start("Desktop", "desktop-model", remoteID, true);
  const client = await start("Mac", "mac-model", localID, false);
  await waitFor("team discovery", async () => {
    const res = await fetch(client.base + "/admin/status", {headers:auth(client.admin)});
    if (!res.ok) throw new Error("admin status " + res.status);
    const status = await res.json();
    return status.resources.some(r => r.id === remoteID && r.online);
  });
  async function cli(device,...args) {
    return promisify(execFile)(binary,args,{env:{...process.env,RELAYPOOL_HOME:device.dir,RELAYPOOL_LISTEN:new URL(device.base).host}});
  }
  assert.equal(JSON.parse((await cli(client,"check","Mac")).stdout).transport,"Loopback");
  await cli(client,"private-only","on");
  assert.equal(JSON.parse((await cli(client,"private-only")).stdout).private_only,true);
  await assert.rejects(cli(client,"check","OpenRouter fallback"),e=>e.code===1 && JSON.parse(e.stdout).reachable===false);
  await cli(client,"private-only","off");
  const secondClient = await start("Second client","spare-model",randomUUID(),false);
  await waitFor("second client discovery", async () => {
    const r=await fetch(secondClient.base+"/admin/status",{headers:auth(secondClient.admin)});
    return r.ok && (await r.json()).resources.some(p=>p.id===remoteID && p.online && p.max_concurrent===2);
  });
  const other = await snapshot(origin,excluded);
  assert.equal(other.resources.length, 0);
  assert.ok(other.stats.resources >= 1);
  const request = {model:"desk-first", messages:[{role:"user",content:"hello"}]};
  async function infer(opts={}) {
    const reply = await send(client.base + "/v1/chat/completions", {...request,...opts});
    const body = await reply.text();
    assert.equal(reply.status, 200, body);
    return body;
  }
  assert.equal(JSON.parse(await infer()).choices[0].message.content, "desktop-model");
  const list = await (await fetch(client.base+"/v1/models")).json();
  assert.ok(list.data.some(m=>m.id==="qwen/secondary:chat"));
  assert.ok(!list.data.some(m=>m.id==="hidden-model"));
  const peerRows=(await snapshot(origin,client.token)).resources.filter(r=>r.id===remoteID);
  assert.equal(peerRows.length,1);
  assert.deepEqual(peerRows[0].models,["desktop-model","qwen/secondary:chat"]);
  assert.equal(JSON.parse(await infer({model:"qwen/secondary:chat"})).choices[0].message.content,"qwen/secondary:chat");
  assert.equal(JSON.parse(await infer({model:"pool:desk-first:QWEN/Secondary:Chat"})).choices[0].message.content,"qwen/secondary:chat");
  const streamed = await infer({stream:true});
  assert.match(streamed,/desktop-model/);
  assert.match(streamed,/data: \[DONE\]/);
  // Exercise both shared validators. The fixture reports what arrived at the backend.
  for (const reasoning_effort of ["low","high"]) {
    const wire = await infer({model:"qwen/secondary:chat",stream:true,reasoning_effort});
    assert.ok(wire.includes(`"reasoning_content":"${reasoning_effort}"`));
    assert.match(wire,/data: \[DONE\]/);
  }
  const job = JSON.parse(await infer({model:"qwen/secondary:chat",reasoning_effort:"high"}));
  assert.equal(job.choices[0].message.reasoning_content,"high");
  // Two independent consumers hold both desktop slots. A third request can finish locally.
  const hold = {model:"desktop-only",stream:true,messages:[{role:"user",content:"hold the stream"}]};
  const live = await Promise.all([client,secondClient].map((c,i) => send(c.base+"/v1/chat/completions",{...hold,model:i===0?"desktop-only":"pool:desktop-only:qwen/secondary:chat"})));
  try {
    assert.ok(live.every(r=>r.status===200));
    const status = await (await fetch(desk.base+"/admin/status",{headers:auth(desk.admin)})).json();
    assert.equal(status.resources.find(r=>r.id===remoteID).in_flight,2);
    const busy = await send(client.base+"/v1/chat/completions",{...request,model:"desktop-only"});
    assert.equal(busy.status,429);
    assert.equal(busy.headers.get("retry-after"),"1");
    assert.equal(JSON.parse(await infer()).choices[0].message.content,"mac-model");
  } finally { releaseStreams(); }
  await Promise.all(live.map(r=>r.text()));
  assert.equal(JSON.parse(await infer()).choices[0].message.content,"desktop-model");
  const localReport = async (c,scope,extra="") => {
    const r = await fetch(c.base+"/admin/analytics?scope="+scope+"&hours=1"+extra,{headers:auth(c.admin)});
    assert.equal(r.status,200);
    return r.json();
  };
  const observed = await localReport(client,"local");
  assert.ok(observed.summary.busy_skips >= 1 && observed.summary.usage_samples >= 3);
  assert.ok(observed.summary.ttft_samples>=1);
  const hosted=await waitFor("team analytics upload",async()=>{
    const r=await localReport(client,"team","&pool=desktop-only");
    return r.summary.requests===3 && r;
  });
  assert.equal(hosted.summary.succeeded,2);
  assert.equal(hosted.summary.failed,1);
  assert.equal(hosted.summary.output_tokens,8);
  assert.equal(hosted.summary.output_samples,2);
  assert.equal(hosted.sync.enabled,true);
  assert.ok(hosted.summary.throughput_samples>=2);
  assert.ok(hosted.recent.every(e=>e.role==="client"));
  const webLogin = await completeLogin(await fetch(origin+"/dashboard/login",{redirect:"manual"}), "lab");
  assert.equal(webLogin.status,303);
  const headers = {Cookie:webLogin.headers.get("set-cookie").split(";")[0]};
  const dashboard = await fetch(origin+"/dashboard",{headers,redirect:"manual"});
  assert.equal(dashboard.status,200);
  assert.match(await dashboard.text(),/Team analytics/);
  const webReport = await fetch(origin+"/dashboard/report?hours=1&pool=desktop-only",{headers});
  assert.equal(webReport.status,200);
  const webData = await webReport.json();
  assert.equal(webData.summary.requests,hosted.summary.requests);
  assert.ok(webData.recent.every(event=>event.device_name && event.device_id));
  const unrelated=await fetch(origin+"/v1/analytics?hours=1",{headers:auth(excluded)});
  assert.equal((await unrelated.json()).summary.requests,0);
  const inv = await snapshot(origin,client.token);
  const peer = inv.resources.find(r => r.id === remoteID);
  assert.ok(peer.token);
  const denied = await send(peer.base_url + "/chat/completions", request,auth(excluded));
  assert.ok([401,403].includes(denied.status), "unrelated device denied");
  // Join from a separate identity, use the newly visible backend, then switch teams.
  const invite = await send(client.base + "/admin/invites",{},auth(client.admin));
  assert.equal(invite.status,200);
  const inviteBody = await invite.json();
  const join = await send(origin + "/v1/invites/join",inviteBody,auth(excluded));
  assert.equal(join.status,200);
  const member = (await snapshot(origin,excluded)).resources.find(r => r.id === remoteID);
  const unselected = await send(member.base_url + "/chat/completions",{...request,model:"hidden-model"},auth(member.token));
  assert.ok([400,403,404].includes(unselected.status));
  const admitted = await send(member.base_url + "/chat/completions",{...request,model:"qwen/secondary:chat"},auth(member.token));
  assert.equal(admitted.status,200);
  const replay = await send(origin + "/v1/invites/join",inviteBody,auth(excluded));
  assert.equal(replay.status,404);
  const different = await register("Another private team","other");
  const moveInvite = await send(origin+"/v1/invites",{},auth(different));
  assert.equal(moveInvite.status,200);
  const moved = await send(origin+"/v1/invites/join",await moveInvite.json(),auth(excluded));
  assert.equal(moved.status,200);
  // An issued grant remains usable through its bounded life. The old team cannot issue a new one.
  assert.ok(!(await snapshot(origin,excluded)).resources.some(r=>r.id===remoteID));
  const stale = await send(origin+"/v1/access",{token:member.token,resource_id:remoteID},auth(desk.token));
  assert.equal(stale.status,403);
  const granted = await send(member.base_url+"/chat/completions",{...request,model:"desktop-model"},auth(member.token));
  assert.equal(granted.status,200);
  // A client-side exclusion leaves the resource available to other routers.
  await cli(client, "resource", "pause", remoteID);
  assert.equal(JSON.parse(await infer()).choices[0].message.content, "mac-model");
  const directChat = () => send(member.base_url+"/chat/completions",{...request,model:"desktop-model"},auth(member.token));
  assert.equal((await directChat()).status,200);
  await cli(client, "resource", "resume", remoteID);
  // A host pause takes effect immediately, even with an unexpired ticket.
  await cli(desk, "sharing", "pause");
  assert.equal((await directChat()).status,503);
  const localChat = () => send(desk.base+"/v1/chat/completions",{...request,model:"desktop-model"});
  assert.equal((await localChat()).status,200);
  await cli(desk, "resource", "pause", remoteID);
  await cli(desk, "sharing", "resume");
  assert.equal((await directChat()).status,503);
  assert.equal((await localChat()).status,503);
  await cli(desk, "resource", "resume", remoteID);
  assert.equal((await directChat()).status,200);
  const pause = await send(client.base+"/admin/pause",{paused:true},auth(client.admin));
  assert.equal(pause.status,200);
  assert.equal((await send(client.base+"/v1/chat/completions",request)).status,503);
  assert.equal((await send(client.base+"/admin/pause",{paused:false},auth(client.admin))).status,200);
  await stop(desk.child);
  // Advance only the stopped relay's last heartbeat past its expiry in this disposable D1 database.
  await db.prepare("UPDATE devices SET last_seen=0 WHERE id=?").bind(peer.device_id).run();
  const newcomer = await start("New team device","new-local",randomUUID(),false);
  await waitFor("offline resources visible on a newly enrolled device",async()=>{
    const r = await fetch(newcomer.base+"/admin/status",{headers:auth(newcomer.admin)});
    if (!r.ok) return false;
    const {resources} = await r.json();
    return [remoteID,openRouterID].every(id=>resources.some(item=>item.id===id && item.online===false));
  });
  const directory = await snapshot(origin,newcomer.token);
  for (const id of [remoteID,openRouterID]) {
    const resource = directory.resources.find(item=>item.id===id);
    assert.equal(resource.online,false);
    assert.equal(resource.token,"");
  }
  const visibleModels = await (await fetch(newcomer.base+"/v1/models")).json();
  assert.ok(!visibleModels.data.some(model=>["desktop-model","test/offline"].includes(model.id)));
  assert.equal(JSON.parse(await infer()).choices[0].message.content, "mac-model");
  const backupID=randomUUID();
  await start("Evening relay","after-hours",backupID,true);
  await waitFor("new grant for replacement relay", async () => {
    const status=await (await fetch(newcomer.base+"/admin/status",{headers:auth(newcomer.admin)})).json();
    return status.resources.some(r=>r.id===backupID && r.online);
  });
  await mf.dispose();
  mf=undefined;
  const offGrid=await send(newcomer.base+"/v1/chat/completions",{...request,model:"after-hours"});
  assert.equal(offGrid.status,200,await offGrid.clone().text());
  assert.equal((await offGrid.json()).choices[0].message.content,"after-hours");
  console.log("PASS  OIDC device approval and polling, private discovery, peer routing, SSE, multi-client slot spillover, local and team analytics, web dashboard, invite and access revocation, pause/resume, offline inventory, failover, and team inference while the Worker is stopped");
}
try { await main(); } finally {
  releaseStreams();
  await Promise.all([...children].map(stop));
  for (const server of servers) { server.closeAllConnections(); await new Promise(r => server.close(r)); }
  if (mf) await mf.dispose();
  await rm(scratch, {recursive:true,force:true});
}
