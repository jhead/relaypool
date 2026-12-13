import { aptDownload } from "./apt.js";
import { db, HttpError, json, now, requireValue } from "./common.js";
import { dashboardSession, signOut } from "./dashboard-auth.js";
import { dashboardPage } from "./dashboard.js";
import { analytics, dashboardReport, ingest, RETENTION_MS } from "./telemetry.js";
import { activate, authorize, beginLogin, callback, poll, start } from "./enrollment.js";
import { access, authenticate, heartbeat, invite, join, revoke, snapshot } from "./teams.js";

async function handle(request, env) {
  const url = new URL(request.url), path = url.pathname;
  requireValue(url.origin === env.PUBLIC_ORIGIN, 400, "Control plane origin does not match PUBLIC_ORIGIN");
  if (path.startsWith("/apt/") && (request.method === "GET" || request.method === "HEAD")) {
    const download = aptDownload(path);
    requireValue(download, 404, "Unknown APT repository file");
    return Response.redirect(download, 302);
  }
  const route = request.method + " " + path;
  if (route === "GET /" || route === "GET /dashboard/" || route === "GET /dashboard") {
    if (await dashboardSession(request, env)) return dashboardPage();
    return new Response(null, {status:303, headers:{Location:"/dashboard/login", "Cache-Control":"no-store"}});
  }
  if (route === "GET /dashboard/signed-out") return dashboardPage(true);
  if (route === "POST /dashboard/logout") return signOut(request, env);
  if (route === "GET /dashboard/report") {
    const session = await dashboardSession(request, env);
    requireValue(session, 401, "Sign in again");
    return dashboardReport(request, env, session);
  }
  if (route === "GET /dashboard/login" || path.startsWith("/v1/enroll/") || path === "/activate" || path === "/auth/callback") {
    const { success } = await env.PUBLIC_LIMIT.limit({ key: path + ":" + (request.headers.get("CF-Connecting-IP") || "local") });
    requireValue(success, 429, "Too many requests. Try again in one minute");
    switch (route) {
      case "GET /dashboard/login": return authorize(env);
      case "POST /v1/enroll/start": return start(request, env);
      case "POST /v1/enroll/poll": return poll(request, env);
      case "GET /activate": return activate(request, env);
      case "POST /activate": return beginLogin(request, env);
      case "GET /auth/callback": return callback(request, env);
    }
  }
  if (route === "GET /health") return json({ status: "ok" });
  requireValue(path.startsWith("/v1/"), 404, "Unknown route");
  const device = await authenticate(request, env);
  switch (route) {
    case "POST /v1/telemetry": return ingest(request, env, device);
    case "GET /v1/analytics": return analytics(request, env, device);
    case "GET /v1/snapshot": return snapshot(env, device);
    case "POST /v1/heartbeat": return heartbeat(request, env, device);
    case "POST /v1/access": return access(request, env, device);
    case "POST /v1/invites": return invite(env, device);
    case "POST /v1/invites/join": return join(request, env, device);
  }
  if (request.method === "DELETE" && path.startsWith("/v1/devices/")) return revoke(env, device, path.slice("/v1/devices/".length));
  throw new HttpError(404, "Unknown route");
}

export default {
  async fetch(request, env) {
    try { return await handle(request, env); }
    catch (error) {
      if (error instanceof HttpError) return json({ error: error.message }, error.status);
      // Error messages can contain provider details or bound values. Never log
      // request bodies, bearer credentials, callback query strings or JWTs.
      console.error("RelayPool control plane failed", error.name);
      return json({ error: "Control plane temporarily unavailable" }, 500);
    }
  },
  async scheduled(_event, env) {
    await env.DB.batch([
      ...["oidc_flows","dashboard_flows","dashboard_sessions","enrollments","invites"].map(table => db(env, "DELETE FROM " + table + " WHERE expires<=?", now())),
      db(env, "DELETE FROM request_events WHERE started_ms<?", Date.now() - RETENTION_MS)
    ]);
  }
};
