# RelayPool for macOS

Open RelayPool.app on macOS 14 or newer. The three-node icon in the menu bar opens a compact status panel. The dashboard opens on launch, and RelayPool appears in the Dock and Cmd-Tab switcher. Click its Dock icon to reopen a closed dashboard. You can close the dashboard while keeping the router running.

## Connect resources

1. For team access, open **Team**, enter `https://relaypool.jxh.io` or your own Worker URL, and choose **Start device enrollment**. Open the approval page, verify the displayed code, and sign in with the identity provider configured for that deployment.
2. Choose **Add resource** at the top of **Overview**, **Team**, or **This device**. Choose a detected **Ollama**, **LM Studio**, or **llama.cpp** server, **OpenAI**, **OpenRouter**, or **OpenAI-compatible endpoint** for a custom URL. The local presets check standard ports and already configured local endpoints without credentials. **Set up** prefills the default URL even if the server requires a key. RelayPool queries its model catalog and selects a sole chat model automatically. For a multi-model server, tick the models to expose or use **Select all**. Search narrows the list and **Select matches** adds every matching ID within the 256-model limit. Enter any missing ID with **Add model**. Uncheck an ID to remove it. The star selects the default. Refreshing the catalog keeps your selections, including IDs on a sleeping device. On a protected endpoint, enter its key settings and click **Find models**. Use **Add API key** to create a Keychain entry or specify an environment variable. Changing the URL clears the credential selection.
3. To contribute, open **Sharing settings**, turn on team contribution, bind to your Tailscale IP and port (for example `100.64.0.10:11459`), and enter the corresponding base address (`http://100.64.0.10:11459`). With contribution disabled, this Mac can still consume team resources and route to its own local backends.
4. Set the resource’s **Simultaneous request limit** to match the number of parallel slots on the inference server. Start with one slot per local server and raise it when your model fits and the backend supports it. All models selected on a resource share its slots, request-rate limit, credential and provider key limit. The defaults are one slot for compatible servers and four for OpenAI and OpenRouter. The resource list shows occupied slots and distinguishes a busy backend from an offline device.
5. Create a **Routing pool** to pick members, order fallback, or distribute concurrent requests with **Least busy first**. When a member is full, the router tries another eligible member. If the entire pool is busy, the client receives HTTP 429 and a retry interval. Use the pool name as the inference model to pick the first available selected model from an eligible resource. To request an exact model, use `pool:<pool-name>:<model-id>`, for example `pool:auto:qwen/qwen3-32b`. In **Overview**, click the model name under a backend and copy an exact selector for the built-in `auto` pool.
6. Copy the inference URL from the tray or dashboard into your OpenAI-compatible chat client. **Team** can generate or redeem an invite.

When you add a resource on this Mac, its router connects to the backend. If you share that resource, teammates reach it through this Mac, including when the backend is a Tailscale server, OpenAI or OpenRouter. To keep a desktop’s model server available while your Mac sleeps, configure and share it from the desktop’s RelayPool service. Each resource in Overview shows the device that routes its requests.

**Check connection** on a resource tests the path from this Mac. For a Tailscale endpoint the result identifies the path when available. Enable **Private inference** on **This device** to restrict new inference to loopback or verified Tailscale routes. Team grants renew in the background and expire within five minutes. [Private inference and WSL setup](../docs/teams.md#tailscale-and-private-inference)

<img src="catalog.png" width="440" alt="Resource catalog with detected servers, an already configured server and hosted options">

## Connect a coding client

Open **Overview → Connect a client**. Choose Codex, Claude Code, OpenCode or Hermes. Select a pool or model to preview its configuration. Use **Copy config** for manual setup, or add a profile or provider when available. Start a fresh session with **Copy command**. [Configuration files and safe removal](../docs/clients.md)

## Free up a GPU

In the menu bar or **Overview**, use the pause icon beside a resource. Pause a local GPU to stop new requests to it from this Mac and your team, while other servers can still serve requests. Pausing a remote resource skips it on this Mac only. To free a Windows desktop GPU for gaming, [pause it on WSL](../docs/linux.md#pause-inference) if that’s where its router runs.

- **Share with team** appears when this Mac is enrolled and configured to share. Turn it off to block incoming team requests while continuing to use the local endpoint.
- **Pause all** stops new local and team requests through this Mac. **Resume all** preserves your individual resource and sharing choices.

Active requests finish normally. These settings survive restarting RelayPool. Pausing does not unload models, stop the inference server, or block direct access outside RelayPool.

## Analyze inference traffic

Choose **Analytics** from the sidebar or tray. **This device** can report requests routed by this Mac or requests it served for teammates. **Team** retrieves the enrolled team’s report from the control plane. Enable **Team → Share request metrics with team** on each participating device. Sharing starts with new requests and is independent of contributing inference. Reports include model, pool, resource names, outcomes, timings and reported usage. Prompts and completions stay out of analytics. Choose 1 hour, 24 hours, 7 days, or 30 days and filter by pool, model, and resource. Reports refresh while this page is open. The export button writes a JSON report with the active filters.

Request volume, successes, failures, cancellations, fallbacks, and busy skips describe routing outcomes. Latency and time to first token have separate median and 95th-percentile measurements. Observed streaming generation speed measures output tokens per second after the first token. Token and cost totals are shown with their sample counts because some endpoints omit usage data. Select a resource, model, or pool breakdown, then open a recent request to inspect its attempts, HTTP status, timings, and routing reasons. **Issues only** also includes successful requests that took multiple attempts.

<img src="analytics-preview.png" width="395" alt="Local analytics with example latency, token, and routing data">

## Power controls

The tray popover and **This device** control the same wake session on this Mac. The switches start off.

- **Prevent idle sleep** holds a native IOKit assertion while RelayPool runs. The screen can dim, turn off and lock normally. macOS releases the assertion when the process exits. Lid closure is a separate sleep trigger. [Apple’s idle-sleep assertion](https://developer.apple.com/documentation/iokit/kiopmassertiontypepreventuseridlesystemsleep)
- **Keep awake with lid closed** is for a MacBook serving inference with its screen shut, including without an external display. On each activation, macOS requests administrator approval for `pmset -a disablesleep 1`, a system-wide setting that also affects manual sleep and other apps. The app displays an active session after the guard and macOS confirm the change. Keep the Mac on a ventilated surface. Apple also supports closed-display operation with power, an external display, keyboard and mouse. [Apple’s power-management source](https://github.com/apple-oss-distributions/PowerManagement/blob/main/pmset/pmset.m) · [Apple’s closed-display guidance](https://support.apple.com/en-us/102501)

Turning off the lid switch, quitting RelayPool, or losing the app process ends its session. A temporary administrator-authorized process restores normal sleep. While the session is active, it checks the setting and reapplies it when the Mac switches between AC and battery power. The app also ends the lid session at 15% remaining battery when running on battery power, or on serious or critical thermal pressure. If another utility already disabled sleep, RelayPool leaves that setting under its existing owner’s control. The global switch is shared across utilities.

An abrupt power loss or termination of the privileged guard can interrupt restoration. After reopening RelayPool, use **Restore normal sleep** if offered. You can also check `pmset -g` for `SleepDisabled`; to deliberately restore normal system sleep, run `sudo pmset -a disablesleep 0`. This build uses a macOS authorization dialog per closed-lid session, with no installed login daemon or sudoers rule.

## OpenAI API

Choose **Add resource → OpenAI**, paste an [API key](https://platform.openai.com/api-keys) and click **Find models**. Select one or more chat or reasoning models, star the default and click **Save resource**. The app stores the key in Keychain and restarts its router, so save when idle. When using a separately started router, enter the name of its key environment variable instead.

Team sharing lets teammates use your API credits through this Mac. Set concurrency and requests per minute here and check [spending in OpenAI](https://platform.openai.com/usage). [Routing and API support](../agent/README.md#openai-api)

## OpenRouter credentials

Set a monthly or lifetime spending limit on a dedicated key in OpenRouter. On the Mac, enter a positive requests-per-minute limit and set **Maximum allowed key limit** to the largest provider cap you want to allow. RelayPool checks that cap and the key’s remaining balance before each request.

**This device** and **Overview** show usage against the verified key limit. OpenRouter chooses the provider, handles provider failover and enforces spending. RelayPool controls concurrency and request rate, with no local cost reservations. [How OpenRouter limits work](../agent/README.md#openrouter-limits)

When RelayPool starts its own router, its resource editor can save provider keys to macOS Keychain. The default generated variable begins with `RELAYPOOL_BACKEND_`. Saving a new key restarts the managed router. The resource configuration stores only its environment variable name. To remove a saved secret, open Keychain Access and delete the matching account under the service `app.relaypool.menu.backend`.

When a separate `relaypool serve` is already running, the app attaches to it. Set provider environment variables when starting that daemon. Quitting the menu bar app stops only a helper that the app launched.

## Build locally

Requires the Swift 5.9+ toolchain and Go as specified in the sibling agent module. From the `mac` directory run:

```sh
./build-app.sh
open build/RelayPool.app
```

The script builds a native app for the current Mac architecture and embeds the matching router helper and application icon. Supply an output directory as the first argument to choose another destination. Production builds use the single valid Developer ID Application identity in the current keychains. To select a particular certificate, set `RELAYPOOL_SIGN_IDENTITY` to its 40-character fingerprint from `security find-identity -v -p codesigning`. Use the same signing class, team and bundle identifier across releases so Keychain can recognize upgrades. For a personal build you can select an Apple Development identity. The first transition from an ad hoc build can require one fresh Keychain approval per saved key. Use `RELAYPOOL_SIGN_IDENTITY=-` only for isolated development builds. Public distribution also needs Apple notarization.

Run `swift test` to exercise the authenticated status/config protocol, legacy pool compatibility, and loopback URL restrictions. The app defaults to `127.0.0.1:11458` and uses the admin token under `~/.relaypool`. Set `RELAYPOOL_HOME` and `RELAYPOOL_LISTEN` in the launching environment when running a separate test instance.
