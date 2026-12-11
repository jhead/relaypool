import { base64url } from "jose";

export const now = () => Math.floor(Date.now() / 1000);
export const random = (length = 32) => base64url.encode(crypto.getRandomValues(new Uint8Array(length)));
export const digest = async value => base64url.encode(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value))));
export const db = (env, sql, ...args) => env.DB.prepare(sql).bind(...args);

export class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}
export function requireValue(value, status, message) {
  if (!value) throw new HttpError(status, message);
}
export function boundedString(value, max) {
  return typeof value === "string" && value.trim().length > 0 && value.length <= max && !/[\x00-\x1f\x7f]/.test(value);
}

export async function readBody(request, max = 256 * 1024) {
  const reader = request.body?.getReader();
  requireValue(reader, 400, "Request body required");
  const decoder = new TextDecoder();
  let body = "";
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > max) {
      await reader.cancel();
      throw new HttpError(413, "Request body too large");
    }
    body += decoder.decode(value, { stream: true });
  }
  return body + decoder.decode();
}
export async function readJSON(request, maxBytes) {
  requireValue(request.headers.get("content-type")?.split(";")[0].trim() === "application/json", 415, "Send application/json");
  const body = await readBody(request, maxBytes);
  let data;
  try { data = JSON.parse(body); } catch { throw new HttpError(400, "Invalid JSON"); }
  requireValue(data && typeof data === "object" && !Array.isArray(data), 400, "JSON object required");
  return data;
}
export const json = (value, status = 200) => Response.json(value, { status, headers: { "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff" } });
export const loopback = host => host === "localhost" || host.endsWith(".localhost") || host.startsWith("127.") && /^\d+\.\d+\.\d+\.\d+$/.test(host) || host === "[::1]";

export function validBaseURL(value, origin) {
  if (!boundedString(value, 2048)) return false;
  let url;
  try { url = new URL(value); } catch { return false; }
  if (url.username || url.password || url.search || url.hash || !url.pathname.endsWith("/v1")) return false;
  const host = url.hostname.toLowerCase();
  if (loopback(host)) return loopback(new URL(origin).hostname) && ["https:", "http:"].includes(url.protocol);
  const parts = host.split(".");
  const tailnet = host.endsWith(".ts.net") || /^\[fd7a:115c:a1e0:/.test(host) ||
    parts.length === 4 && parts.every(p => /^\d+$/.test(p)) && parts[0] === "100" && Number(parts[1]) >= 64 && Number(parts[1]) <= 127;
  return url.protocol === "https:" || (tailnet && url.protocol === "http:");
}
