# RelayPool

RelayPool gives applications on your Mac or Linux machine one OpenAI-compatible endpoint, **`http://127.0.0.1:11458/v1`**. In the request’s `model` field, use a pool name for its default model behavior or an exact model ID to route across resources that offer it. Each request runs on one backend. Multiple requests can use different devices at the same time.

![RelayPool dashboard with an example team, two available backends, and a completed request](mac/preview.png)

*Dashboard preview with example resources.*

Model routing ignores differences in ASCII capitalization across backends. Each backend receives its advertised spelling. If one backend offers multiple case variants, use an exact spelling to select one there. Provider prefixes, punctuation, and quantization suffixes remain significant.

## Start on a Mac

1. Download `RelayPool-macOS-arm64.dmg` from [GitHub Releases](https://github.com/jhead/relaypool/releases), open it, and drag **RelayPool** to **Applications**. Launch it from Applications. The menu bar item opens the dashboard and provides endpoint and pause controls. The app starts its bundled router.
2. For a local trial, run a Metal-enabled `llama-server` on this Mac with a GGUF model you already have. Giving it an alias makes the model ID predictable.
   ```sh
   llama-server -m /path/to/model.gguf --alias m4-chat --host 127.0.0.1 --port 8080 -ngl 99
   ```
3. In **This device → Add resource**, enter a name and your server URL, such as `http://127.0.0.1:8080`. RelayPool queries `GET /v1/models`. Check the models you want to expose, or select all models in the catalog. Use the star to choose the default, then save the resource. All selected models share its endpoint, credentials, concurrency and limits. For a protected server, enter the backend key settings and click **Find models**. Leave contribution off for a private backend.
4. Point your client at the local endpoint and select `auto`. For SDKs that require an API key, supply a placeholder such as `local`.

```sh
curl http://127.0.0.1:11458/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"auto","messages":[{"role":"user","content":"Say hello in five words."}],"stream":true}'
```

A routing-only Mac can skip the llama.cpp steps. Once its device is enrolled, its inventory includes the online resources advertised by its team. The 48 GB Mac can contribute any model served by its own llama.cpp process. You choose the model and context size when launching that server. [llama.cpp server guide](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md)

## Connect your devices

### Install with APT on Ubuntu or Debian

On Ubuntu 22.04 or newer (including WSL), or Debian 12 or newer, register the signed repository once and install the package. It includes the CLI and a systemd user service for amd64 and arm64.

```sh
curl -fsSLo /tmp/relaypool.sources https://relaypool.jxh.io/apt/relaypool.sources &&
  sudo install -m 0644 /tmp/relaypool.sources /etc/apt/sources.list.d/relaypool.sources &&
  sudo apt update && sudo apt install relaypool
```

Enroll a new device as your normal user, then start the service. For a contributor, add your llama.cpp and Tailscale flags to the enrollment command. [Contributor setup](agent/README.md)

```sh
/usr/bin/relaypool enroll --control https://relaypool.jxh.io
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
```

Inspect the service with `systemctl --user status relaypool` and follow its logs with `journalctl --user -u relaypool -f`. To keep the user service running after logout on a booted Linux system, use `sudo loginctl enable-linger "$USER"`. WSL also needs a running distro and systemd. Without a user manager, use `/usr/bin/relaypool serve` in a terminal.

**Upgrades.** Run `sudo apt update && sudo apt install --only-upgrade relaypool` and restart the running router with `systemctl --user restart relaypool` when active requests have finished.

**Switching from the shell installer.** Existing devices can reuse their enrollment and resources. After installing the package, run the following as the account that ran the original installer. This moves the legacy binary and unit to a backup, then starts the packaged unit. Review any custom unit changes before migrating.

```sh
(
  set -eu
  saved=$(mktemp -d "$HOME/.relaypool-install-backup.XXXXXX")
  systemctl --user stop relaypool.service
  unit="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/relaypool.service"
  if [ -f "$unit" ]; then mv "$unit" "$saved/relaypool.service"; fi
  if [ -f "$HOME/.local/bin/relaypool" ]; then mv "$HOME/.local/bin/relaypool" "$saved/relaypool"; fi
  systemctl --user daemon-reload
  systemctl --user reenable relaypool.service
  systemctl --user start relaypool.service
)
hash -r
```

### Install the RTX contributor directly in WSL Ubuntu

For one GPU, register its llama.cpp server once, from the WSL distro that runs it. Point the WSL relay at `http://127.0.0.1:8080/v1`. Your Mac discovers that resource after joining the team and reaches the WSL relay over Tailscale. Leaving the Mac asleep has no effect on the WSL resource.

If both machines already advertise that same server, keep the WSL entry. Check it with a pool containing just that entry, replace the Mac’s duplicate in your custom pools, then remove the duplicate under **This device** on the Mac. Each relay enforces its own concurrency limit, so advertising one GPU twice can send it twice the intended load.

Start your CUDA llama.cpp server, then run this in Ubuntu as your normal user:

```sh
curl -fsSL https://relaypool.jxh.io/install.sh | sh -s -- --rtx
```

The installer downloads and verifies the Linux release for your CPU, discovers models at `http://127.0.0.1:8080/v1`, and enrolls the desktop under your existing RelayPool account. Open the printed URL and approve it with your passkey. All discovered models share one slot. Append `--max-concurrent 2` when your llama.cpp server is configured for two parallel requests, or `--llama-url URL` if it uses a different port. The installer starts a systemd user service when available. Otherwise it runs the router in the foreground.

With Tailscale in the distro, the installer binds the contributor to its tailnet IP. With Tailscale on Windows, the installer prints a PowerShell command for Tailscale Serve on port 8443. That port must be free and Windows localhost forwarding to WSL must work. Run the printed command to let your Mac reach the contributor. For a custom network setup, use `--enroll` with explicit network and model flags. Run `curl -fsSL https://relaypool.jxh.io/install.sh | sh` to install just the CLI under `~/.local/bin`.

**Deploy the control plane once** using the [Cloudflare and OIDC setup](cloud/README.md). Use the same Worker URL on every device. In the Mac app's **Team** view, enroll the Mac and approve its device code in your browser. Use the same identity when enrolling your own desktop. A new account starts with a private team.

**On the RTX desktop**, run the CUDA build of llama.cpp inside WSL2 with a model that fits your configuration. For example, use `--alias desktop-chat --host 127.0.0.1 --port 8080 --parallel 2 -ngl 99`. List the advertised model IDs from the extracted release with `./relaypool models --url http://127.0.0.1:8080`.

From the extracted AMD64 Linux release, the following command enrolls the WSL device, registers its running model, and starts a systemd user service. Replace the Worker origin and tailnet hostname. Run this inside the distro that hosts llama.cpp. The installer displays the browser URL and device code. Use repeated `--model ID` options to select specific models, or `--all-models` to select all compatible IDs currently advertised. A single advertised model can be selected automatically.

```sh
./install-linux.sh --control https://YOUR-WORKER.workers.dev \
  --name "RTX desktop" --llama-url http://127.0.0.1:8080/v1 --all-models --max-concurrent 2 \
  --listen 127.0.0.1:11459 --advertise https://DESKTOP.YOUR-TAILNET.ts.net
```

For this example, use Tailscale Serve in the same network namespace to forward HTTPS from the advertised name to the **contributor** port. A typical invocation is `tailscale serve --bg http://127.0.0.1:11459`. Check the exact HTTPS URL it prints. A public HTTPS reverse proxy can forward to the same port. The client/admin listener on 11458 belongs on loopback. Team invitations grant application access. A friend using a private tailnet also needs network reachability to the contributor. [Tailscale Serve](https://tailscale.com/docs/reference/tailscale-cli/serve)

Set the router limit to the concurrency your model can actually sustain. For a one-slot Qwen server, use `--parallel 1` on llama.cpp and `--max-concurrent 1` during enrollment. The contributor counts active streams from every teammate and its own local applications.

The Linux service starts when the user's systemd manager starts. For unattended sessions, arrange for the distro and its user manager to run after boot. On a Linux host, user lingering is one option. In WSL2, Windows must also start the distro. To run in the foreground instead, use `./relaypool enroll` with the flags above and `--serve`. [WSL systemd setup](https://learn.microsoft.com/en-us/windows/wsl/systemd)

## Keeping a Mac awake

Use **Prevent idle sleep** in the menu bar popover or **This device** to keep the Mac available while letting its display turn off. For a headless MacBook, **Keep awake with lid closed** requests administrator approval for a temporary system-wide sleep override. Turning it off or quitting the app restores normal sleep. Both controls start off. See the [Mac power controls and recovery notes](mac/README.md#power-controls).

## Configure your pools

In **Routing pools**, create a pool such as `everyday`. Choose resources and their order. For desktop-first routing, choose the ordered strategy and arrange the members as follows.

| Priority | Resource | Role |
| --- | --- | --- |
| 1 | RTX desktop | Primary backend while the desktop is available |
| 2 | M4 Max | Second local option when the laptop is awake |
| 3 | OpenRouter | Paid fallback using the model and limits you select |

Choose **Least busy first** to balance by the fraction of each backend’s capacity in use. Ordered pools also spill over when the preferred member is full. Discovery advertises occupancy, and the contributor makes the final admission decision. A stream occupies its slot until completion or cancellation. If every member is full, the router returns HTTP 429 with retry guidance. Use `"model":"everyday"` for the pool’s default routing, a bare model ID to target that exact model automatically, or `"model":"pool:everyday:qwen/large"` to require that model within this pool. The local `/v1/models` endpoint lists routable models and pool aliases. The router substitutes the upstream model ID for the selected resource. Each client's pool settings are local, so you can keep a separate pool containing only your own machines for private workloads. Resources and online status are discovered team-wide. Relays verify short-lived team access grants before accepting requests. Content sent to a team member's backend is visible to that backend. Including OpenRouter in a pool permits requests to go to that provider.

For OpenRouter, add a resource on a machine that will be available when needed. Enter the exact provider model ID, set its requests-per-minute limit, and use a **dedicated, capped OpenRouter key**. Configure the provider's key cap at or below the app's budget. Detailed key requirements and storage instructions are in the [router guide](agent/README.md). Only the contributing machine needs the provider credential. [OpenRouter key and rate limits](https://openrouter.ai/docs/api/reference/limits)

## Analytics

[Open the team dashboard](https://relaypool.jxh.io/dashboard) in a browser and sign in with the same account you used to enroll your devices. Choose 1 hour, 24 hours, 7 days or 30 days. Filter by sending device, model, resource, pool or outcome. Search by request ID or routing labels and open a row to see each attempt. The latest page refreshes about every 30 seconds.

The dashboard counts each shared client request once, even when another device served it. Devices can go offline without losing previously uploaded history. Summaries cover the newest 10,000 matches. You can page through all matching logs in the 30-day window.

Open **Analytics** in the Mac dashboard for request volume, failures, fallback and capacity skips, token usage, reported cost, p50/p95 latency, streaming time to first token, and observed output tokens per second. Choose a time range or filter by pool, backend or model. Select a request to inspect the routing attempts and their durations. Export a filtered report as JSON.

Local reports distinguish this device’s client requests from work it served for peers. **Share request metrics with team** enables metadata uploads for new client requests on that device. This setting defaults off and works independently of resource contribution. On WSL, add `--share-analytics` during enrollment to opt in. Reports contain model, resource and pool names. They exclude message text, generated content, keys and provider error bodies. Missing token/cost/timing values have explicit sample counts.

![Native Analytics view showing volume, latency, tokens and routing breakdown with example data](mac/analytics-preview.png)

Local history retains up to 50,000 completed requests over 30 days. Team history is held in D1 for 30 days. Native reports summarize up to 10,000 matching records and include the latest 60 traces. The app marks sampled reports when that aggregation limit is reached. Token and dollar amounts come from upstream usage fields. OpenRouter’s conservative budget reservations are tracked separately.

## Teams and privacy

Use **Team** to create a one-time invite and share its code privately. Joining moves the invited account and its devices into the destination team. Use a separate account for compute that must stay in a separate team. The dashboard exposes aggregate online counts across the deployment. Named devices, resource addresses, and models are scoped to the active team.

Cloudflare handles enrollment, invites, background resource discovery and optional team analytics. Updated relays refresh scoped, signed grants in the background and verify them locally. Prompts and streamed tokens travel from the requesting router to the serving relay and its backend. If Cloudflare is down, already-enrolled devices with valid grants can start requests until the grants expire, up to five minutes after issue. Revoking access stops new grants. An already-issued grant can admit a request until expiry. Accepted streams may finish. A llama.cpp server on the calling device runs independently. Older relays or control planes can still require online authorization.

### Tailscale and private inference

On the Mac, choose **Check connection** on a resource. In Terminal, run `relaypool check "RTX desktop"` with your resource name. If names coincide, use its ID from `relaypool status`. The check opens a connection to the configured port without sending a prompt or provider key. It distinguishes a verified tailnet connection from loopback and public HTTPS. It reports a direct, peer-relayed or DERP path when the local Tailscale daemon can identify it. Reachability is specific to the device doing the check. A reachable port can still have no model loaded.

Turn on **Private inference** under **This device**, or run `relaypool private-only on` against the running service. Read the setting with `relaypool private-only` and restore ordinary routing with `relaypool private-only off`. The setting applies to new inference on that router. Eligible llama.cpp backends use loopback or a verified Tailscale node. A shared route requires a compatible relay enforcing the same restriction on its upstream hop. Public backends and OpenRouter are excluded. Cloudflare still handles background team coordination. Tailscale may carry encrypted packets over the internet when devices are apart or require a relay. [Tailscale connection types](https://tailscale.com/docs/reference/connection-types)

For a WSL service enforcing private inbound connections, run Tailscale inside the distro and bind RelayPool’s peer port to that node’s Tailscale IP. A Windows-side reverse proxy hides the original peer socket from WSL. Clients can still use a verified Tailscale Serve address in private mode when the WSL host runs in ordinary mode and enforces the private upstream hop for that request.

## Build and verify

| Component | From the source directory |
| --- | --- |
| macOS app | `./mac/build-app.sh ./dist` on a Mac with Swift and Go |
| Native CLI | `cd agent && go build -o relaypool .` |
| Both Linux bundles | `./scripts/package-linux.sh ./dist` |
| Router tests | `cd agent && go test -race ./...` |
| Cloud tests | `cd cloud && npm ci && npm test` |
| Mac tests | `cd mac && swift test` |
| Two-device smoke test | Install the locked cloud dependencies, then run `node scripts/smoke.mjs` from this directory |

The smoke test runs the real Worker in a local Workers/D1 runtime and Go daemons with temporary identities. Its simulated identity provider exchanges authorization codes with PKCE and signs ID tokens with an ephemeral RSA key. The model fixtures return distinguishable outputs so the test can check which backend handled each request. It exercises device approval, discovery, multi-client concurrency and spillover, local and team analytics, streaming, invite redemption, access revocation, pause/resume, fallback after a contributor exits, and team inference after the Worker is stopped.

A separate hardware smoke test passed on Apple Silicon using the installed llama.cpp Metal backend and a small GGUF model. Hosted passkey sign-in, GPU execution on the Windows desktop, tailnet reachability between physical devices, and live OpenRouter billing still require a configured deployment. The Mac build script supports a stable Apple signing identity. See the [Mac build guide](mac/README.md) for local certificate selection.

## Releases

Version tags in the form `vX.Y.Z` run the release workflow. It publishes the notarized Apple Silicon app, Linux AMD64 and ARM64 bundles, and checksums. The hosted WSL installer is promoted through a separate Cloudflare deployment. [Public downloads](https://github.com/jhead/relaypool/releases) · [Maintainer release guide](RELEASES.md)
