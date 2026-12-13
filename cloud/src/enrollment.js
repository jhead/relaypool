import { createRemoteJWKSet, jwtVerify } from "jose";
import { boundedString, db, digest, HttpError, json, now, random, readBody, readJSON, requireValue } from "./common.js";
import { startDashboardSession } from "./dashboard-auth.js";

const lifetime = 600;
const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ";
const cleanCode = code => (code || "").replace(/[- ]/g, "").toUpperCase();
const esc = text => String(text).replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;");
const metadataCache = new Map();

export async function start(request, env) {
  const { name } = await readJSON(request);
  requireValue(boundedString(name, 128), 400, "Choose a device name of 1–128 characters");
  const secret = random();
  const code = Array.from(crypto.getRandomValues(new Uint8Array(10)), byte => alphabet[byte % alphabet.length]).join("");
  await db(env, "INSERT INTO enrollments(secret_hash,code_hash,device_id,name,expires) VALUES(?,?,?,?,?)",
    await digest(secret), await digest(code), crypto.randomUUID(), name.trim(), now() + lifetime).run();
  const userCode = code.slice(0, 5) + "-" + code.slice(5);
  return json({ device_code: secret, user_code: userCode, verification_uri: env.PUBLIC_ORIGIN + "/activate",
    verification_uri_complete: env.PUBLIC_ORIGIN + "/activate?code=" + userCode, expires_in: lifetime, interval: 3 });
}

export async function poll(request, env) {
  const { device_code } = await readJSON(request);
  requireValue(boundedString(device_code, 128), 400, "Device code required");
  const secretHash = await digest(device_code);
  const row = await db(env, "SELECT approved_user,device_id FROM enrollments WHERE secret_hash=? AND expires>?", secretHash, now()).first();
  requireValue(row, 410, "Device code expired or unknown");
  if (!row.approved_user) return json({ status: "pending" }, 202);
  // Deterministic issuance lets the CLI retry after a lost response. A redeemed
  // enrollment never creates the device a second time after revocation.
  const token = "rp_dev_" + await digest("relaypool-device-v1\0" + device_code);
  const [,,device] = await env.DB.batch([
    db(env, `INSERT INTO devices(id,user_id,name,token_hash)
      SELECT device_id,approved_user,name,? FROM enrollments
      WHERE secret_hash=? AND consumed=0 AND approved_user IS NOT NULL AND expires>?`, await digest(token), secretHash, now()),
    db(env, "UPDATE enrollments SET consumed=1 WHERE secret_hash=? AND approved_user IS NOT NULL AND expires>?", secretHash, now()),
    db(env, "SELECT d.id FROM devices d JOIN enrollments e ON e.device_id=d.id WHERE e.secret_hash=? AND e.expires>?", secretHash, now())
  ]);
  requireValue(device.results.length, 410, "Device approval expired or revoked");
  return json({ token, device_id: row.device_id });
}

function page(title, body, authorizationOrigin = "") {
  // Browsers also use the referrer policy when setting Origin on a form POST.
  // Send only the origin on the confirmation page so its code stays out of Referer.
  const referrerPolicy = authorizationOrigin ? "strict-origin" : "no-referrer";
  return new Response(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${title} · RelayPool</title>
<style>*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#102324;color:#e7f2ee;font:16px/1.5 system-ui,sans-serif;padding:24px}main{width:min(100%,440px);background:#193234;border:1px solid #335254;border-radius:20px;padding:36px}header{color:#94decb;font-size:14px;font-weight:650;letter-spacing:.04em}h1{font-size:30px;line-height:1.12;letter-spacing:-.04em;margin:26px 0 18px}p{color:#cbded8}input,button{font:inherit;border-radius:8px;padding:10px 14px}input{color:#f2faf7;background:#102324;border:1px solid #5c817a;width:100%;margin:6px 0 16px}button{border:0;background:#b2f2d7;color:#123329;font-weight:650;cursor:pointer}code{font-size:18px;letter-spacing:.12em;color:#bef3dc}strong{overflow-wrap:anywhere}a{color:#b2f2d7}</style><main><header>RelayPool</header><h1>${title}</h1>${body}</main></html>`,
    { headers: { "content-type": "text/html; charset=utf-8", "cache-control": "no-store", "referrer-policy": referrerPolicy, "x-content-type-options": "nosniff",
      "content-security-policy": "default-src 'none'; style-src 'unsafe-inline'; form-action 'self' " + authorizationOrigin + "; base-uri 'none'; frame-ancestors 'none'" } });
}

async function pendingEnrollment(env, code) {
  requireValue(/^[A-Z2-9]{10}$/.test(code), 400, "Check the device code and try again");
  const row = await db(env, "SELECT secret_hash,name FROM enrollments WHERE code_hash=? AND expires>? AND approved_user IS NULL", await digest(code), now()).first();
  requireValue(row, 410, "Device code expired or already approved");
  return row;
}

export async function activate(request, env) {
  const code = cleanCode(new URL(request.url).searchParams.get("code"));
  if (!code) return page("Connect a device", '<form method="get" action="/activate"><label>Code shown on your device<input name="code" required maxlength="12" placeholder="XXXXX-XXXXX" autofocus autocomplete="off"></label><button>Continue</button></form>');
  const row = await pendingEnrollment(env, code);
  const authorizationOrigin = new URL((await provider(env)).authorization_endpoint).origin;
  return page("Approve this device?", `<p>Only continue if you started enrollment on <strong>${esc(row.name)}</strong> and its screen shows this code.</p><p><code>${code.slice(0,5)}-${code.slice(5)}</code></p><p>This device will be able to use and contribute resources on your team.</p><form method="post" action="/activate"><input type="hidden" name="code" value="${code}"><button>Sign in and approve</button></form>`, authorizationOrigin);
}

async function provider(env) {
  const issuer = env.OIDC_ISSUER;
  requireValue(issuer && env.OIDC_CLIENT_ID && env.OIDC_CLIENT_SECRET, 503, "Identity provider is not configured");
  const url = new URL(issuer);
  requireValue(url.protocol === "https:" && !url.search && !url.hash && !url.username && !url.password, 503, "Invalid identity provider configuration");
  const cached = metadataCache.get(issuer);
  if (cached && cached.expires > now()) return cached;
  const response = await fetch(issuer.replace(/\/$/, "") + "/.well-known/openid-configuration", { redirect: "manual" });
  requireValue(response.ok, 502, "Identity provider discovery failed");
  const meta = await response.json();
  requireValue(meta.issuer === issuer && [meta.authorization_endpoint, meta.token_endpoint, meta.jwks_uri].every(v => typeof v === "string" && new URL(v).protocol === "https:"), 502, "Invalid identity provider metadata");
  const entry = { ...meta, keys: createRemoteJWKSet(new URL(meta.jwks_uri)), expires: now() + 3600 };
  metadataCache.set(issuer, entry);
  return entry;
}

export async function beginLogin(request, env) {
  requireValue(request.headers.get("Origin") === env.PUBLIC_ORIGIN, 403, "Return to the device approval page, reload it, and choose Sign in and approve again.");
  const form = new URLSearchParams(await readBody(request, 1024));
  const row = await pendingEnrollment(env, cleanCode(form.get("code")));
  return authorize(env, row.secret_hash);
}

export async function authorize(env, enrollment = null) {
  const meta = await provider(env);
  const state = (enrollment ? "" : "web.") + random(), session = random(), nonce = random(), verifier = random();
  const keys = [await digest(state), await digest(session)];
  if (enrollment) {
    await db(env, "INSERT INTO oidc_flows(state_hash,session_hash,enrollment,nonce,verifier,expires) VALUES(?,?,?,?,?,?)",
      ...keys, enrollment, nonce, verifier, now() + lifetime).run();
  } else {
    await db(env, "INSERT INTO dashboard_flows(state_hash,session_hash,nonce,verifier,expires) VALUES(?,?,?,?,?)",
      ...keys, nonce, verifier, now() + lifetime).run();
  }
  const url = new URL(meta.authorization_endpoint);
  for (const [key, value] of Object.entries({ response_type: "code", scope: "openid", client_id: env.OIDC_CLIENT_ID, redirect_uri: env.PUBLIC_ORIGIN + "/auth/callback", state, nonce, code_challenge: await digest(verifier), code_challenge_method: "S256" })) url.searchParams.set(key, value);
  return new Response(null, { status: 303, headers: {
    Location: url.href, "Cache-Control": "no-store", "Referrer-Policy": "no-referrer",
    "Set-Cookie": (enrollment ? "__Host-rp_session=" : "__Host-rp_web_flow=") + session + "; Path=/; HttpOnly; Secure; SameSite=Lax; Max-Age=600"
  } });
}

export async function callback(request, env) {
  const query = new URL(request.url).searchParams;
  const state = query.get("state"), code = query.get("code");
  const dashboard = state?.startsWith("web.");
  const cookie = dashboard ? /(?:^|;\s*)__Host-rp_web_flow=([A-Za-z0-9_-]{43})(?:;|$)/
    : /(?:^|;\s*)__Host-rp_session=([A-Za-z0-9_-]{43})(?:;|$)/;
  const session = cookie.exec(request.headers.get("Cookie") || "")?.[1];
  requireValue(boundedString(state, 128) && boundedString(code, 4096) && session, 400, "Sign-in was cancelled or the browser session is missing");
  const table = dashboard ? "dashboard_flows" : "oidc_flows";
  const flow = await db(env, `DELETE FROM ${table} WHERE state_hash=? AND session_hash=? AND expires>? RETURNING *`, await digest(state), await digest(session), now()).first();
  requireValue(flow, 400, "Sign-in expired. Start sign-in again");
  const meta = await provider(env);
  const response = await fetch(meta.token_endpoint, { method: "POST", redirect: "manual", headers: { "content-type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({ grant_type: "authorization_code", code, redirect_uri: env.PUBLIC_ORIGIN + "/auth/callback", client_id: env.OIDC_CLIENT_ID, client_secret: env.OIDC_CLIENT_SECRET, code_verifier: flow.verifier }) });
  requireValue(response.ok, 401, "Identity provider declined sign-in");
  const { id_token } = await response.json();
  let subject;
  try {
    const { payload } = await jwtVerify(id_token, meta.keys, { issuer: env.OIDC_ISSUER, audience: env.OIDC_CLIENT_ID, algorithms: ["RS256"], requiredClaims: ["exp","iat","sub","nonce"], clockTolerance: 5 });
    requireValue(payload.nonce === flow.nonce && boundedString(payload.sub, 255) && payload.iat <= now() + 5, 401, "Invalid ID token");
    if (payload.azp !== undefined || (Array.isArray(payload.aud) && payload.aud.length > 1)) requireValue(payload.azp === env.OIDC_CLIENT_ID, 401, "Invalid authorized party");
    subject = payload.sub;
  } catch { throw new HttpError(401, "Identity provider returned an invalid ID token"); }

  const userId = await digest(JSON.stringify([env.OIDC_ISSUER, subject]));
  const teamId = "personal_" + userId;
  const statements = [
    db(env, "INSERT OR IGNORE INTO teams(id,name) VALUES(?,?)", teamId, "Team " + userId.slice(0,6)),
    db(env, "INSERT OR IGNORE INTO users(id,team_id) VALUES(?,?)", userId, teamId)
  ];
  if (!dashboard) statements.push(db(env, "UPDATE enrollments SET approved_user=? WHERE secret_hash=? AND approved_user IS NULL AND expires>?", userId, flow.enrollment, now()));
  const results = await env.DB.batch(statements);
  if (dashboard) return startDashboardSession(env, userId);
  requireValue(results[2].meta.changes === 1, 410, "Device code expired or already approved");
  const done = page("Device approved", '<p>Return to your device to finish enrollment. You can close this window.</p><a href="/dashboard">Open team dashboard</a>');
  done.headers.append("Set-Cookie", "__Host-rp_session=; Path=/; HttpOnly; Secure; SameSite=Lax; Max-Age=0");
  return done;
}
