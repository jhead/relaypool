# Cloudflare control plane

A Cloudflare Worker handles sign-up, device approval, team discovery and issuance of scoped inference grants. D1 stores the device directory, team memberships, credential hashes, expiring enrollment grants and voluntarily shared request metrics. A scheduled Worker removes expired grants and request metrics hourly. Prompts, completions and upstream API keys stay with the inference clients and contributors.

## Production on jxh.io

Use `https://relaypool.jxh.io` as the control-plane URL on each device. Check [service health](https://relaypool.jxh.io/health) to verify the public endpoint. Browser-based device approval requires an OIDC application with the exact callback `https://relaypool.jxh.io/auth/callback`.

The hosted Worker also serves the WSL bootstrap installer and content-addressed Linux archives. Maintainers deploy this installer separately after a tagged GitHub release. Use the private production configuration for the intended account. [GitHub release guide](../RELEASES.md)

From this directory, run `../scripts/prepare-linux-downloads.sh /path/to/release-archives` before a production deployment. Use the directory containing the published AMD64 and ARM64 tarballs, or build both with `../scripts/package-linux.sh`. The preparation script embeds their SHA-256 hashes in the installer and stages the files under `linux-downloads/`. Then run these commands after `npm ci`.

```sh
npx wrangler d1 migrations apply DB --remote --config wrangler.production.toml
npx wrangler deploy --config wrangler.production.toml
```

Manage the hosted issuer, OIDC client ID and D1 binding in the operator’s local `wrangler.production.toml`. Store `OIDC_CLIENT_SECRET` in the Worker’s **Settings → Variables and Secrets**. A deployment template with example identifiers is included in the repository. [Production Wrangler template](wrangler.production.example.toml)

## Deploy

You need a Cloudflare account with Workers and D1 enabled, a Worker hostname, and an OIDC application. The included configuration supports Auth0 Universal Login, passkeys and open registration. An alternative provider must supply OpenID discovery, RS256 ID tokens, authorization code with S256 PKCE and `client_secret_post` authentication.

1. Install Node.js 22.13 or newer. Run the following commands from this directory.

   ```sh
   npm ci
   npm test
   npx wrangler login
   npx wrangler d1 create relaypool
   ```

2. For a new deployment, copy `wrangler.production.example.toml` to the Git-ignored `wrangler.production.toml`. Enter the Cloudflare account ID and the returned D1 UUID. Choose a Worker name and set `PUBLIC_ORIGIN` and the custom-domain route to your host. A workers.dev deployment can use `workers_dev = true`, omit the custom-domain `routes` setting, and set `PUBLIC_ORIGIN` to the corresponding workers.dev HTTPS origin. Omit its trailing slash. For a deployment serving only the API, remove the optional `[assets]` section. Set the rate limiter namespace ID to a positive integer unique within your Cloudflare account. [Cloudflare D1 setup](https://developers.cloudflare.com/d1/get-started/) · [Rate limiting](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/)

3. In Auth0, create a **Regular Web Application**. Enable the authorization code grant, RS256 signing and the POST client-secret authentication method. Set its Allowed Callback URL to `https://<worker-host>/auth/callback`. Enable a database connection for the app, allow sign-ups and turn on passkeys in the connection's authentication methods. Auth0 controls whether users can also sign in with another method. Enter the discovery document's exact `issuer` value in `OIDC_ISSUER` (Auth0 commonly includes a trailing slash). Put the application's Client ID in `OIDC_CLIENT_ID`. [Auth0 application settings](https://auth0.com/docs/get-started/applications/application-settings) · [Auth0 passkeys](https://auth0.com/docs/authenticate/database-connections/passkeys)

4. Apply the migration and deploy. Set the secret through Wrangler's secure prompt. Device approval becomes available once the secret is set. [Cloudflare Worker secrets](https://developers.cloudflare.com/workers/configuration/secrets/)

   ```sh
   npx wrangler d1 migrations apply DB --remote --config wrangler.production.toml
   npx wrangler deploy --config wrangler.production.toml
   npx wrangler secret put OIDC_CLIENT_SECRET --config wrangler.production.toml
   ```

5. Open `https://<worker-host>/health` and look for `{"status":"ok"}`. Enroll a Mac and a WSL device with the same identity. Check that a second account sees its own empty team, then create and redeem an invitation. Use a team pool to send a request to the other device. Each contributor needs a reachable HTTPS address or a Tailscale address accessible from the consuming device.

## Local development

`npm test` runs the handlers against the production schema in SQLite with a signing test IdP. It exercises browser consent, PKCE, ID-token validation, repeated enrollment polls, isolation, invitations, stale heartbeats and device revocation.

To run the actual Worker runtime and a local D1 database, leave `PUBLIC_ORIGIN` at `http://localhost:8787`, set the OIDC variables for a development application, register `http://localhost:8787/auth/callback` with that provider, and place `OIDC_CLIENT_SECRET="…"` in a private `.dev.vars` file. Use the same `localhost` spelling in the client and browser.

```sh
npx wrangler d1 migrations apply DB --local
npx wrangler dev --port 8787
```

## Device and team lifecycle

- Enrollment starts on the device. In a browser, compare the displayed device name and code, then sign in to approve it. Codes expire after ten minutes. The CLI receives a new credential bound to that device. Matching OIDC issuer and subject values enroll additional devices into the same account.
- The first enrollment creates a personal team. Each account has one active team. Joining an invitation moves all the account's devices and contributed resources together. Every existing team member can invite a friend. An invitation can be used once within 24 hours. Invitations from a member who subsequently moves teams become invalid.
- The directory includes each registered resource's model, kind, endpoint and device name within your active team. Cross-team statistics contain only system-wide counts of online devices and resources. Devices become offline after 90 seconds without a heartbeat. Updated agents preserve configured entries when paused or unhealthy. An empty configured inventory withdraws sharing. Legacy agents sending only an empty resource list withdraw their entries.
- A routed request presents a ticket scoped to one requesting device, contributing device, resource and team. Updated relays verify the ticket signature, issuer, audience, team, resource, host membership version and lifetime locally. Tickets expire after five minutes. Revocation prevents renewal, while previously issued tickets can authorize new requests until expiry. Disabling sharing or removing the resource at the host takes effect locally. Earlier agents use the online access endpoint, which checks current membership. A stream already accepted may complete.
- To revoke a lost device, use another enrolled device under the same account. Read its `GET /v1/snapshot` response, identify the lost device in `devices`, and send `DELETE /v1/devices/<id>` using the other device's bearer credential. The Worker deletes the lost device and its advertised resources. If all devices are lost, enroll a replacement first.
- Region-local rate limiting on public enrollment endpoints allows 60 requests per route per minute per client IP. These limits protect the control plane. Inference rate and spending limits are enforced by the contributing agent and provider.

## Web dashboard

Open `/dashboard` on the Worker origin. Apply migration `0007_dashboard.sql` before deploying. Browser login uses the existing OIDC client and `/auth/callback` with its own one-time state, PKCE verifier, nonce and browser cookie. It creates no device credentials. The browser receives a 12-hour Secure, HttpOnly session cookie. D1 stores the token hash and membership version. Changing teams invalidates the session. Signing out ends this dashboard session and leaves device enrollment and the identity provider session intact.

`GET /dashboard/report` requires a browser session. The server resolves team membership inside the reporting transaction. It accepts the analytics filters plus `device` (sending device ID), `status` and a literal search `q` over request ID, model, resource and pool. Send the returned `end` and `next` as `end` and `before` with the same filters to fetch the next 25 records. The log can page beyond the aggregate sample. The browser dashboard reads the same opt-in records as native team reports.

## HTTP contract

All `/v1` routes except the two enrollment endpoints require a device Bearer token. JSON POST bodies use `Content-Type: application/json`. Errors have the shape `{"error":"message"}`.

| Method and path | Input | Result |
| --- | --- | --- |
| `POST /v1/enroll/start` | `{name}` | `device_code`, `user_code`, `verification_uri`, `verification_uri_complete`, `expires_in`, `interval` |
| `GET /activate` | Optional `?code=…` | Code entry or device confirmation page |
| `POST /activate` | Same-origin form containing `code` | Browser redirect to IdP |
| `GET /auth/callback` | IdP authorization code, state and browser cookie | Device approval or browser dashboard session |
| `POST /v1/enroll/poll` | `{device_code}` | HTTP 202 pending, HTTP 200 with `{token,device_id}`, or HTTP 410 after expiry/revocation |
| `POST /v1/telemetry` | `{team_id,events:[…]}` | Idempotent batch of 1–50 completed client request records. Returns `{ok,inserted}` |
| `GET /v1/analytics` | Optional `hours`, `pool`, `model`, `resource` | Team summary, latency percentiles, 24 time buckets, breakdowns and recent route attempts |
| `POST /v1/heartbeat` | `{resources:[…],configured_resources?:[…]}` | Atomically replaces this device’s shared relay inventory and current availability (up to 64 relays) |
| `GET /v1/snapshot` | — | `team`, team `resources` with per-resource tickets and capacity samples, global `stats`, caller `device_id`, own account's `devices` |
| `POST /v1/access` | `{resource_id,token}` | HTTP 200 on authorization; HTTP 403 for an invalid ticket |
| `POST /v1/invites` | Empty object | `{code,expires_at}` |
| `POST /v1/invites/join` | `{code}` | `{ok,team_id}` |
| `DELETE /v1/devices/<id>` | — | HTTP 200 on revocation |
| `GET /health` | — | Public process health |

Resource IDs are globally unique stable strings of 1–96 letters, digits, underscores or hyphens. Base URLs end in `/v1`. The control plane accepts HTTPS and HTTP over Tailscale addresses (including MagicDNS names ending in `.ts.net`). Loopback endpoints are available when the control plane itself uses a loopback development origin. Set the agent's advertised address to the contributor's protected inference proxy. A raw upstream endpoint bypasses contributor authorization.

Each heartbeat entry includes `id`, `name`, `base_url`, `model`, and `kind`, with optional `models`, `max_concurrent`, `in_flight`, and `private_peer`. Updated contributors send their full shared inventory in `configured_resources` and the currently healthy subset in `resources`. Both lists advertise the contributor’s relay URL. A paused, stopped, or unhealthy contributor can send an empty healthy list while retaining its configured entries. Removing an entry from the configured list removes it from the directory. An empty configured list unshares everything. Clients that omit `configured_resources` continue to replace the entire inventory with `resources`.

A teammate’s snapshot includes `configured_models` for each relay. While the relay is online, `model` and `models` describe the healthy selection. When a health check fails or the contributor’s heartbeat expires, they describe the configured selection. An offline relay remains visible without an access ticket. The online access endpoint also rejects earlier tickets for unavailable relays. Revoking the device removes its directory entries.

The `private_peer` flag identifies a llama contributor that supports private inference admission. Legacy contributors default to false. An online relay must advertise the capability in both heartbeat lists. Clients verify the Tailscale path locally before sending a private request, and the contributor verifies the inbound connection and upstream destination.

### Resource concurrency

Each heartbeat can report a resource's configured `max_concurrent` (1–1024) and active request count `in_flight` (0–1024). Both fields are integers. A contributor running an older agent or a row registered before the capacity migration defaults to one slot and zero reported requests. A resource can briefly report more active requests than its current limit while earlier streams finish.

Team snapshots include both fields and `sampled_at`, the Unix timestamp of the most recent heartbeat. A router can use the counts to estimate available capacity on online peers. The contributing agent makes the admission decision using its current request count, so two callers can safely select the same peer between heartbeats. Offline resources retain their last sample and provide no usable ticket. Cross-team statistics continue to expose aggregate online device and resource counts.

### Team Analytics

Enable `share_analytics` on each device whose client-side request activity you want in team reports. A resource host can service its teammates while keeping its own requests private. The originating client reports each request once, including its route attempts. Upload retries are idempotent per team, device and request ID. A device that changes teams cannot upload its former team's buffered events to that team.

Each record contains the request ID, start time, pool, chosen model and resource labels, success/error/cancelled status, HTTP status, duration and optional time to first token, token counts and reported USD cost. Each of up to 32 attempts carries the model and resource labels, HTTP status, duration and a fixed reason code. The Worker projects only these fields into D1. Prompts, generated text, upstream headers and free-form error messages are excluded. Team members can see team records from the last 30 days, including records created before a contributor left. Other teams receive only aggregate online device and resource counts.

Supply `hours=1` through `hours=720` to the report endpoint (default 24). Optional exact-match pool, model and resource filters apply to the final routing decision. The group `(unassigned)` covers requests that ended without a chosen label. The summary includes the number of requests, success/error/cancellation counts, fallback requests (multiple recorded attempts), recorded capacity skips, input/output token totals and reported costs. Separate input, output and cost sample counts distinguish a reported zero from missing data. Each breakdown also includes the number of requests that reported output tokens. Cancellation has its own counter. The failed count includes requests ending in an error.

Latency and time-to-first-token percentiles use nearest-rank P50 and P95. Output speed is measured across successful streams with at least two reported output tokens and a positive interval after the first token. It divides the sum of subsequent tokens by the sum of those intervals in seconds. Missing percentiles and rates are null. Reports cover up to the newest 10,000 requests matching the filters and set `truncated` when that aggregate sample omits older matches. Each breakdown includes the top 100 groups by request count. The recent list includes the newest 60 matching records. A series of 24 buckets includes quiet periods.

### Models served by one backend

A resource can advertise an ordered `models` array of up to 256 distinct model IDs, each up to 256 characters. The required `model` string names its default and must appear in the array. IDs are case-sensitive and the Worker preserves their spelling and order. Older contributors can keep sending just `model`. Every snapshot returns both fields, including a one-element list for earlier registrations.

For example, a single llama.cpp server can advertise `"model":"chat"` and `"models":["chat","code"]`. Both choices use that server's resource ID, authorization ticket and shared concurrency limit. It counts as one online resource in statistics. A heartbeat replaces the device's full advertised inventory, including model availability, in one transaction. The heartbeat payload accepts up to 4 MiB and 64 entries per list.
