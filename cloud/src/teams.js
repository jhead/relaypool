import { base64url, SignJWT, jwtVerify } from "jose";
import { boundedString, db, digest, HttpError, json, now, random, readJSON, requireValue, validBaseURL } from "./common.js";

const ONLINE_SECONDS = 90;
const TICKET_SECONDS = 300;
const MAX_CONCURRENCY = 1024;
const validId = value => typeof value === "string" && /^[A-Za-z0-9_-]{1,96}$/.test(value);

export async function authenticate(request, env) {
  const bearer = request.headers.get("Authorization")?.match(/^Bearer ([A-Za-z0-9_-]{32,128})$/i)?.[1];
  requireValue(bearer, 401, "Device authentication required");
  const device = await db(env, "SELECT id,user_id,token_hash FROM devices WHERE token_hash=?", await digest(bearer)).first();
  requireValue(device, 401, "Device credentials expired or revoked");
  return device;
}

function advertisements(resources, origin) {
  requireValue(Array.isArray(resources) && resources.length <= 64, 400, "Send up to 64 resources per list");
  const byId = new Map();
  for (const resource of resources) {
    requireValue(resource && validId(resource.id) && !byId.has(resource.id), 400, "Each resource needs a unique id");
    requireValue([resource.name, resource.model, resource.kind].every(v => boundedString(v, 256)), 400, "Resource name, model and kind are required");
    requireValue(validBaseURL(resource.base_url, origin), 400, "Invalid resource endpoint. Use HTTPS or a Tailscale address ending in /v1");
    const { max_concurrent = 1, in_flight = 0 } = resource;
    requireValue(Number.isInteger(max_concurrent) && max_concurrent >= 1 && max_concurrent <= MAX_CONCURRENCY, 400, "max_concurrent must be an integer from 1 to 1024");
    requireValue(Number.isInteger(in_flight) && in_flight >= 0 && in_flight <= MAX_CONCURRENCY, 400, "in_flight must be an integer from 0 to 1024");
    const { models } = resource;
    if (models !== undefined) {
      requireValue(Array.isArray(models) && models.length > 0 && models.length <= 256, 400, "Send 1–256 model ids per resource");
      requireValue(models.every(model => boundedString(model, 256)), 400, "Each model id must be 1–256 printable characters");
      requireValue(new Set(models).size === models.length && models.includes(resource.model), 400, "Models must be distinct and include the default model");
    }
    requireValue(resource.private_peer === undefined || typeof resource.private_peer === "boolean", 400, "private_peer must be a boolean");
    requireValue(!resource.private_peer || resource.kind === "llama", 400, "Only llama relays can advertise private peer support");
    byId.set(resource.id, {
      private_peer: resource.private_peer === true,
      id: resource.id, name: resource.name, base_url: resource.base_url, model: resource.model, kind: resource.kind,
      max_concurrent, in_flight, models: models ?? [resource.model]
    });
  }
  return byId;
}

export async function heartbeat(request, env, device) {
  const body = await readJSON(request, 4 * 1024 * 1024);
  const healthy = advertisements(body.resources, env.PUBLIC_ORIGIN);
  const configured = body.configured_resources === undefined ? healthy : advertisements(body.configured_resources, env.PUBLIC_ORIGIN);
  for (const live of healthy.values()) {
    const full = configured.get(live.id);
    requireValue(full && full.base_url === live.base_url && full.kind === live.kind, 400, "Healthy resources must match a configured relay");
    const selected = new Set(full.models);
    requireValue(live.models.every(id => selected.has(id)), 400, "Healthy models must be configured on the relay");
  }

  const entries = [];
  for (const full of configured.values()) {
    const live = healthy.get(full.id);
    const resource = live ?? full;
    const differs = live && (live.model !== full.model || JSON.stringify(live.models) !== JSON.stringify(full.models));
    entries.push([full.id, full.name, full.base_url, resource.model, full.kind, resource.max_concurrent,
      resource.in_flight, resource.models, live ? 1 : 0, differs ? { model: full.model, models: full.models } : null,
      (live ? live.private_peer && full.private_peer : full.private_peer) ? 1 : 0]);
  }
  const statements = [db(env, "DELETE FROM resources WHERE device_id=?", device.id)];
  // A full catalog and its healthy subset can each contain 256 model ids. Keep
  // individual JSON bindings below D1's value limit while replacing the entire device atomically.
  for (let offset = 0; offset < entries.length; offset += 4) {
    statements.push(db(env, `INSERT INTO resources(id,device_id,name,base_url,model,kind,max_concurrent,in_flight,models,available,configured_catalog,private_peer)
      SELECT value->>'$[0]', ?, value->>'$[1]', value->>'$[2]', value->>'$[3]', value->>'$[4]', value->>'$[5]', value->>'$[6]',
        value->>'$[7]', value->>'$[8]', value->>'$[9]', value->>'$[10]'
      FROM json_each(?) WHERE EXISTS (SELECT 1 FROM devices WHERE id=?)`, device.id, JSON.stringify(entries.slice(offset, offset + 4)), device.id));
  }
  statements.push(db(env, "UPDATE devices SET last_seen=? WHERE id=?", now(), device.id));
  try {
    const result = await env.DB.batch(statements);
    requireValue(result.at(-1).meta.changes === 1, 401, "Device credentials revoked");
  } catch (error) {
    if (String(error).includes("UNIQUE constraint failed: resources.id")) throw new HttpError(409, "Resource id already registered");
    throw error;
  }
  return json({ ok: true, ttl_seconds: ONLINE_SECONDS });
}

export async function snapshot(env, device) {
  const current = now();
  const [teamData, inventory, stats, devices] = await env.DB.batch([
    db(env, "SELECT t.id,t.name,u.membership_version FROM teams t JOIN users u ON u.team_id=t.id JOIN devices d ON d.user_id=u.id WHERE d.id=?", device.id),
    db(env, `SELECT r.id,r.name,r.base_url,r.model,r.models,r.configured_catalog,r.available,r.private_peer,r.kind,r.max_concurrent,r.in_flight,d.name AS device_name,d.id AS device_id,
      d.last_seen,d.token_hash,owner.membership_version FROM resources r JOIN devices d ON d.id=r.device_id
      JOIN users owner ON owner.id=d.user_id JOIN users viewer ON viewer.team_id=owner.team_id
      JOIN devices caller ON caller.user_id=viewer.id WHERE caller.id=? ORDER BY d.name,r.name,r.id`, device.id),
    db(env, `SELECT (SELECT COUNT(*) FROM devices WHERE last_seen>?) AS devices,
      (SELECT COUNT(*) FROM resources r JOIN devices d ON d.id=r.device_id WHERE d.last_seen>? AND r.available=1) AS resources`, current - ONLINE_SECONDS, current - ONLINE_SECONDS),
    db(env, "SELECT id,name,last_seen FROM devices WHERE user_id=(SELECT user_id FROM devices WHERE id=?) ORDER BY name,id", device.id)
  ]);
  const team = teamData.results[0];
  requireValue(team, 401, "Device credentials revoked");
  const resources = await Promise.all(inventory.results.map(async row => {
    const { token_hash, membership_version, last_seen, configured_catalog, available, ...resource } = row;
    const online = available === 1 && last_seen > current - ONLINE_SECONDS;
    const models = row.models === null ? [row.model] : JSON.parse(row.models);
    const configured = configured_catalog === null ? { model: row.model, models } : JSON.parse(configured_catalog);
    const token = online ? await new SignJWT({ rid: row.id, team: team.id, viewer_version: team.membership_version, owner_version: membership_version })
      .setProtectedHeader({ alg: "HS256", typ: "relaypool-access+jwt" }).setSubject(device.id)
      .setIssuer(env.PUBLIC_ORIGIN).setIssuedAt(current).setAudience(row.device_id).setExpirationTime(current + TICKET_SECONDS).sign(base64url.decode(token_hash)) : "";
    return { ...resource, private_peer: row.private_peer === 1, model: online ? row.model : configured.model, models: online ? models : configured.models,
      configured_models: configured.models, sampled_at: last_seen, ticket_expires_at: online ? current + TICKET_SECONDS : 0, online, token };
  }));
  return json({ grant_mode: "local-v1", team: { id: team.id, name: team.name, membership_version: team.membership_version }, resources, stats: stats.results[0], device_id: device.id, devices: devices.results });
}

export async function access(request, env, device) {
  const { resource_id, token } = await readJSON(request);
  requireValue(validId(resource_id) && boundedString(token, 2048), 403, "Invalid resource ticket");
  let claims;
  try {
    ({ payload: claims } = await jwtVerify(token, base64url.decode(device.token_hash), {
      audience: device.id, typ: "relaypool-access+jwt", algorithms: ["HS256"], requiredClaims: ["exp","sub","rid","team","viewer_version","owner_version"]
    }));
  } catch { throw new HttpError(403, "Invalid or expired resource ticket"); }
  requireValue(claims.rid === resource_id, 403, "Resource ticket does not match");
  const valid = await db(env, `SELECT 1 FROM resources r JOIN devices host ON host.id=r.device_id
    JOIN users owner ON owner.id=host.user_id JOIN devices caller ON caller.id=? JOIN users viewer ON viewer.id=caller.user_id
    WHERE r.id=? AND host.id=? AND r.available=1 AND host.last_seen>? AND owner.team_id=? AND viewer.team_id=owner.team_id
    AND viewer.membership_version=? AND owner.membership_version=?`,
    claims.sub, resource_id, device.id, now()-ONLINE_SECONDS, claims.team, claims.viewer_version, claims.owner_version).first();
  requireValue(valid, 403, "Resource access has expired");
  return json({ ok: true });
}

export async function invite(env, device) {
  const code = random(24), expires = now() + 86400;
  const issued = await db(env, `INSERT INTO invites(code_hash,team_id,issuer,membership_version,expires)
    SELECT ?,u.team_id,u.id,u.membership_version,? FROM users u JOIN devices d ON d.user_id=u.id WHERE d.id=?`,
    await digest(code), expires, device.id).run();
  requireValue(issued.meta.changes === 1, 401, "Device credentials revoked");
  return json({ code, expires_at: expires });
}

export async function join(request, env, device) {
  const { code } = await readJSON(request);
  requireValue(boundedString(code, 128), 400, "Invite code required");
  const codeHash = await digest(code);
  const current = now();
  // The first statement changes the entire account once. The second consumes
  // the matching invitation in the same transaction, including same-team joins.
  const eligible = `SELECT i.team_id FROM invites i JOIN users issuer ON issuer.id=i.issuer
    WHERE i.code_hash=? AND i.expires>? AND issuer.team_id=i.team_id AND issuer.membership_version=i.membership_version`;
  const [exists] = await env.DB.batch([
    db(env, eligible + " AND EXISTS(SELECT 1 FROM devices WHERE id=?)", codeHash, current, device.id),
    db(env, `UPDATE users SET team_id=(${eligible}),membership_version=membership_version+1
      WHERE id=(SELECT user_id FROM devices WHERE id=?) AND team_id<>(${eligible})`, codeHash, current, device.id, codeHash, current),
    db(env, "DELETE FROM invites WHERE code_hash=? AND EXISTS(SELECT 1 FROM devices WHERE id=?)", codeHash, device.id)
  ]);
  requireValue(exists.results.length, 404, "Invite is invalid, expired or already used");
  return json({ ok: true, team_id: exists.results[0].team_id });
}

export async function revoke(env, caller, target) {
  requireValue(validId(target), 400, "Invalid device id");
  const result = await db(env, "DELETE FROM devices WHERE id=? AND user_id=(SELECT user_id FROM devices WHERE id=?)", target, caller.id).run();
  requireValue(result.meta.changes === 1, 404, "Device not found");
  return json({ ok: true });
}
