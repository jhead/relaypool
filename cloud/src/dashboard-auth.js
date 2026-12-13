import { db, digest, now, random, requireValue } from "./common.js";

const cookieName = "__Host-rp_dashboard";
const lifetime = 12 * 3600;

function redirect(location, token, seconds) {
  return new Response(null, { status: 303, headers: {
    "Location": location, "Cache-Control": "no-store", "Referrer-Policy": "no-referrer",
    "Set-Cookie": cookieName + "=" + token + "; Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=" + seconds
  } });
}

export async function startDashboardSession(env, userId) {
  const token = random();
  await db(env, `INSERT INTO dashboard_sessions(session_hash,user_id,membership_version,expires)
    SELECT ?,id,membership_version,? FROM users WHERE id=?`, await digest(token), now() + lifetime, userId).run();
  return redirect("/dashboard", token, lifetime);
}

async function sessionHash(request) {
  const token = /(?:^|;\s*)__Host-rp_dashboard=([A-Za-z0-9_-]{43})(?:;|$)/.exec(request.headers.get("cookie") || "")?.[1];
  return token ? digest(token) : null;
}

// Use the same membership check inside each reporting transaction. Changing
// teams invalidates an open dashboard, including if the user later returns.
export const DASHBOARD_MEMBERSHIP = `SELECT u.team_id FROM users u JOIN dashboard_sessions s ON s.user_id=u.id
  WHERE s.session_hash=? AND s.expires>unixepoch() AND s.membership_version=u.membership_version`;

export async function dashboardSession(request, env) {
  const hash = await sessionHash(request);
  if (!hash || !await db(env, DASHBOARD_MEMBERSHIP, hash).first()) return null;
  return hash;
}

export async function signOut(request, env) {
  requireValue(request.headers.get("Origin") === env.PUBLIC_ORIGIN, 403, "Sign out from your RelayPool dashboard");
  const hash = await sessionHash(request);
  if (hash) await db(env, "DELETE FROM dashboard_sessions WHERE session_hash=?", hash).run();
  return redirect("/dashboard/signed-out", "", 0);
}
