# Self-host RelayPool on Cloudflare

Run your own team directory, device enrollment and [web dashboard](../cloud/README.md#web-dashboard) with one Worker, one D1 database and an OpenID Connect provider. A single device can route to its own endpoints without this deployment.

The Worker issues scoped grants, tracks availability and collects opt-in request metadata. Your devices connect directly to each other for inference. Prompts, responses and provider keys stay off Cloudflare. A device sharing a hosted API still needs to be online. If the Worker is unreachable, existing grants expire within five minutes and new shared requests fail closed.

## 1. Choose a hostname

Use a free hostname on a [Cloudflare-managed zone](https://developers.cloudflare.com/workers/configuration/routing/custom-domains/) such as `relay.example.com`. Avoid an existing CNAME. Alternatively use `<worker-name>.<account-subdomain>.workers.dev`. Use the same HTTPS origin for every step below.

Install Node.js 22.13 or later and npm. From the repository root, run the following commands. Stay in `cloud/` for the rest of the deployment.

```sh
cd cloud
npm ci
npm test
npx wrangler login
npx wrangler whoami
npx wrangler d1 create relaypool
cp -n wrangler.production.example.toml wrangler.production.toml
```

Record the account ID and database UUID. If Wrangler offers to update the development configuration automatically, decline and use the production file below. The production file is Git-ignored.

## 2. Register a web application

Create a confidential web app in your identity provider. For example, in Auth0 use a **Regular Web Application** and enable the connection your team will use. Set these values for both device approval and dashboard login.

| Setting | Value |
| --- | --- |
| Callback URL | `https://relay.example.com/auth/callback` |
| Grant | Authorization code with PKCE S256 |
| Token endpoint authentication | `client_secret_post` |
| ID token signing | RS256 |
| Scope | `openid` |

Enable passkeys and choose who may sign up at the identity provider. To restrict the deployment to your organization, limit access there. A new user gets a separate personal team until they redeem an invite. [Auth0 passkeys](https://auth0.com/docs/authenticate/database-connections/passkeys)

Open your provider’s `/.well-known/openid-configuration` document. Copy its exact `issuer` value, including any final slash. The authorization, token and JWKS URLs must use HTTPS. Save the client ID and keep the client secret for the secure prompt in step 4.

## 3. Configure the Worker

Edit [the copied template](../cloud/wrangler.production.example.toml). For a standard deployment **delete the entire `[assets]` block**, ending just before `[vars]`. The dashboard is bundled in the Worker. The optional Linux installer assets target the public distribution and are unnecessary for self-hosting.

| Setting | What to enter |
| --- | --- |
| `name` and `account_id` | Your Worker name and Cloudflare account ID |
| `routes` | `[{ pattern = "relay.example.com", custom_domain = true }]` |
| `PUBLIC_ORIGIN` | `https://relay.example.com` without a trailing slash |
| `OIDC_ISSUER` and `OIDC_CLIENT_ID` | The issuer and web application ID from step 2 |
| `database_name` and `database_id` | `relaypool` and the UUID from step 1 |
| `namespace_id` | An unused positive integer string in your account for the [rate limiter](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) |

For workers.dev, remove `routes`, set `workers_dev = true` and replace the origin and callback hostname accordingly. Preserve the `DB` and `PUBLIC_LIMIT` binding names, `migrations_dir` and the hourly cleanup trigger. Keep all secrets out of the TOML file.

## 4. Migrate, deploy and sign in

```sh
npx wrangler deploy --dry-run --config wrangler.production.toml
npx wrangler d1 migrations apply DB --remote --config wrangler.production.toml
npx wrangler deploy --config wrangler.production.toml
npx wrangler secret put OIDC_CLIENT_SECRET --config wrangler.production.toml
```

Confirm that the migration prompt names the intended database. Paste the OIDC client secret at the [Wrangler prompt](https://developers.cloudflare.com/workers/configuration/secrets/). No inference provider credentials are required.

```sh
curl -fsS https://relay.example.com/health
```

Expect `{"status":"ok"}`. This checks the origin and Worker. To verify D1 and OIDC, visit `https://relay.example.com/dashboard` in a browser and sign in. The report starts empty.

## 5. Enroll devices

Use the [standard clients](../README.md#quick-start) with your own control URL. Self-hosting does not require building or signing new clients.

- **Mac** — Open **Team**, enter `https://relay.example.com`, then choose **Start device enrollment**.
- **Linux or WSL** — Run the commands below as the user who will run the service. If the service is already running, stop it when idle before starting enrollment.

```sh
relaypool enroll --control https://relay.example.com --detect --all-models
systemctl --user enable --now relaypool.service
relaypool status
```

Omit `--detect --all-models` to use team resources only. Open the printed link in a browser, compare the device name and code, then approve. Use the same identity on both devices. Changing deployments requires fresh enrollment. Start with a fresh profile when testing alongside an existing deployment.

To test end to end, [share a resource over Tailscale](linux.md#share-a-gpu-over-tailscale) using your own `--control` origin. On a second device, check the resource in **Overview** or run `relaypool check RESOURCE_ID`. Send a chat request to its model. Turn on **Share request metrics with team** on the requesting device before sending the request if you want to verify the dashboard.

## Maintain the deployment

For upgrades, back up D1, review [pending migrations](https://developers.cloudflare.com/d1/reference/migrations/), run `npm ci` and `npm test`, then repeat the migration and deploy commands from step 4. Repeat `secret put` only to rotate the secret. Verify the dashboard and enrollment after each upgrade.

| Symptom | Check |
| --- | --- |
| Origin mismatch | Match `PUBLIC_ORIGIN` exactly to the browser origin, without a path or final slash. |
| Sign-in fails | Check the callback URL, issuer slash, secret, RS256 and POST client authentication. |
| Dashboard returns HTTP 500 | Confirm `DB` points to the intended database and all remote migrations have run. |
| Server appears offline | Check the sharing device, its backend and the peer listener. Cloudflare does not proxy inference. |

See [team privacy and routing](teams.md) and the [Worker reference](../cloud/README.md) for revocation, retention and local development.
