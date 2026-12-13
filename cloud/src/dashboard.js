import { random } from "./common.js";
import { client } from "./dashboard-client.js";
import { styles } from "./dashboard-styles.js";

const paths = {
  team: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M13 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M17 3.3a4 4 0 0 1 0 7.4 M22 21v-2a4 4 0 0 0-3-3.8",
  refresh: "M21 3v6h-6 M3 21v-6h6 M20.5 9A9 9 0 0 0 3.6 8 M3.5 15a9 9 0 0 0 16.9 1",
  logout: "M10 4H4v16h6 M10 12h12 M17 7l5 5-5 5",
  requests: "M2 12h5l3-9 4 18 3-9h5",
  rate: "M22 12A10 10 0 1 1 12 2a10 10 0 0 1 10 10 M7.5 12l3 3 6-6",
  speed: "M21 13a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 13l4-4 M10 1h4",
  tokens: "M12 2 2 7l10 5 10-5z M2 12l10 5 10-5 M2 17l10 5 10-5",
  filter: "M3 7h3m4 0h11 M3 17h11m4 0h3 M10 7a2 2 0 1 1-4 0 2 2 0 0 1 4 0 M18 17a2 2 0 1 1-4 0 2 2 0 0 1 4 0",
  close: "M6 6l12 12 M6 18 18 6",
  search: "M18 10a8 8 0 1 1-16 0 8 8 0 1 1 16 0 M16 16l6 6",
  next: "M9 6l6 6-6 6",
  prev: "M15 6l-6 6 6 6"
};
const icon = key => `<svg aria-hidden="true" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round"><path d="${paths[key]}"/></svg>`;
const brand = `<div class="brand"><svg width="34" height="34" viewBox="0 0 34 34" aria-hidden="true">
  <rect width="34" height="34" fill="#54e3be" rx="10"/><path d="M8 13 24 9 20 25Z" stroke="#07392e" stroke-width="2" fill="none"/>
  <g fill="#07392e"><circle cx="8" cy="13" r="3"/><circle cx="24" cy="9" r="3"/><circle cx="20" cy="25" r="3"/></g></svg>RelayPool</div>`;

function card(id, title) {
  return `<section class="card metric ${id}"><h2><span class="symbol">${icon(id)}</span>${title}</h2>
    <strong id="${id}">—</strong><div class="muted" id="${id}Info"></div></section>`;
}

const dashboard = `
<header><div class="wrap bar">${brand}<div class="team">${icon("team")}<span id="team"></span></div>
  <form action="/dashboard/logout" method="post"><button title="Sign out" aria-label="Sign out">${icon("logout")}<span>Sign out</span></button></form>
</div></header>
<main class="wrap">
  <div class="heading">
    <div><h1>Team analytics</h1><div class="muted" id="updated" role="status">Loading shared metrics…</div></div>
    <div class="controls">
      <div id="range" class="segments" role="group" aria-label="Time range">
        <button data-hours="1">1h</button><button data-hours="24" aria-pressed="true">24h</button><button data-hours="168">7d</button><button data-hours="720">30d</button>
      </div>
      <button id="filters" aria-expanded="false" aria-controls="filterBar">${icon("filter")}<span>Filters</span></button>
      <button id="refresh" aria-label="Refresh" title="Refresh latest requests">${icon("refresh")}</button>
    </div>
  </div>
  <form class="controls card" id="filterBar" hidden>
    <label>Device<select name="device"><option value="">All devices</option></select></label>
    <label>Model<select name="model"><option value="">All models</option></select></label>
    <label>Resource<select name="resource"><option value="">All resources</option></select></label>
    <label>Pool<select name="pool"><option value="">All pools</option></select></label>
    <label>Status<select name="status"><option value="">All statuses</option><option value="success">Success</option><option value="error">Error</option><option value="cancelled">Cancelled</option></select></label>
    <button type="reset">Clear</button>
  </form>
  <div id="notice" role="alert" hidden></div>
  <div id="cards">
    ${card("requests","Requests")}${card("rate","Success rate")}${card("speed","Median latency")}${card("tokens","Total tokens")}
  </div>
  <div id="charts">
    <section class="card chart"><div class="sectionHead">
      <h2>Request volume</h2>
      <div class="legend"><span>Success</span><span>Error</span><span>Cancelled</span></div>
    </div>
    <div id="plot"></div>
    <div id="quality" class="muted"></div>
    </section>
    <section class="card breakdown"><div class="sectionHead"><h2>Requests by</h2>
      <select id="dimension" aria-label="Group requests by">
        <option value="model">Model</option><option value="device">Device</option><option value="resource">Resource</option><option value="pool">Pool</option>
      </select>
    </div><div id="groups"></div></section>
  </div>
  <section class="card log"><div class="sectionHead">
    <h2>Request log</h2>
    <form id="search">${icon("search")}<input name="q" type="search" maxlength="256" placeholder="Search model, resource, pool or ID" aria-label="Search model, resource, pool or request ID"></form>
  </div>
  <div class="tableWrap"><table><thead><tr><th>Started</th><th>Model</th><th>Device</th><th>Resource</th><th>Pool</th><th>Status</th><th>Latency</th><th>Tokens</th><th aria-label="Details"></th></tr></thead>
    <tbody id="rows"></tbody></table></div>
  <p id="empty" hidden></p>
  <div class="pager"><span id="count"></span><button id="prev" aria-label="Previous page" disabled>${icon("prev")}</button><button id="next" aria-label="Next page" disabled>${icon("next")}</button></div>
  </section>
  <footer>Team reports include requests from devices with metrics sharing enabled. Logs retain metadata for 30 days and exclude prompts and responses.</footer>
</main>
<dialog id="detail" aria-labelledby="detailTitle"><div class="sectionHead"><h2 id="detailTitle">Request details</h2><button aria-label="Close" id="close">${icon("close")}</button></div><div id="trace"></div></dialog>`;

export function dashboardPage(signedOut = false) {
  const nonce = random();
  const body = signedOut ? `<main class="signedOut">${brand}<h1>Signed out</h1><a href="/dashboard/login">Sign in again</a></main>`
    : dashboard + `<script nonce="${nonce}">${client}</script>`;
  return new Response(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Team analytics · RelayPool</title><style nonce="${nonce}">${styles}</style></head><body>${body}</body></html>`, {
    headers: {
      "Content-Type": "text/html; charset=utf-8", "Cache-Control": "private, no-store",
      "Referrer-Policy": "strict-origin", "X-Content-Type-Options": "nosniff",
      "Content-Security-Policy": `default-src 'none'; style-src 'nonce-${nonce}'; script-src 'nonce-${nonce}'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`
    }
  });
}
