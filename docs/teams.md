# Using RelayPool with a team

## Connect your devices

1. On the Mac, open **Team**, enter `https://relaypool.jxh.io`, and select **Start device enrollment**. On Linux, follow the [installation guide](linux.md).
2. Open the approval page and confirm the device code. Use the same account for all your devices. Each new account starts with a private team.
3. Enable [sharing on the Mac](../mac/README.md#connect-resources) or [share a Linux GPU](linux.md#share-a-gpu-over-tailscale). Devices that only send requests can leave sharing off.

To add someone else, create a one-time invite in **Team** and share it privately. Joining moves that person's account and its devices to the new team. A teammate also needs network access to the machines sharing models.

Every shared resource depends on the device that advertises it. If that device goes offline, the resource stays visible but cannot serve requests. This includes hosted endpoints such as OpenAI and OpenRouter. Configure them on a machine that stays online. Only that machine needs the provider key.

## Choose a routing pool

In **Routing pools**, create a pool named `everyday`. Choose **Least busy first** to balance by the fraction of slots in use, or set an order to try your desktop first, your laptop second, and OpenRouter last. Busy and offline resources are skipped. If all eligible slots are occupied, the router returns HTTP 429 with a retry interval.

| Client model | Where the request goes |
| --- | --- |
| `auto` | Compatible endpoints (including hosted APIs) first, then OpenAI and OpenRouter |
| `everyday` | A member of your custom pool, using its default model |
| `desktop-chat` | Any available resource serving that model |
| `pool:everyday:desktop-chat` | Only members of that pool serving that model |

Pool definitions belong to each requesting device. All team members discover the same shared inventory. The serving device and its backend can see requests you send them. When you share OpenAI, team requests use your project’s API credits. If you include OpenRouter, use a [dedicated key with a spending cap](../agent/README.md#openrouter-limits).

## Tailscale and private inference

Choose **Check connection** on a Mac or run `relaypool check "RTX desktop"` on Linux. Use the resource ID from `relaypool status` if names overlap. The check tests the configured port from this device without sending a prompt. A reachable server may still need to load a model.

Enable **This device → Private inference** on Mac or run `relaypool private-only on` on Linux. New requests can use only loopback or verified Tailscale paths to compatible servers. A compatible relay enforces the restriction on the final hop. This excludes OpenAI, OpenRouter and other public backends. Run `relaypool private-only` to inspect the setting or `relaypool private-only off` to disable it.

For private inbound connections in WSL, [run Tailscale in the distro](linux.md#tailscale-runs-inside-linux). A Windows reverse proxy hides the original peer address from WSL. A private client can still use a verified Tailscale Serve URL with a WSL host in ordinary mode. Tailscale may use a direct connection or an encrypted relay. [Connection types](https://tailscale.com/docs/reference/connection-types)

Cloudflare handles enrollment, discovery, and optional analytics. Inference travels directly between routers and the selected backend. Routers refresh signed grants in the background. If the control plane is unavailable, existing grants allow new requests until expiry, at most five minutes after issue. Revoked devices lose access on the same schedule. Active streams can finish.

## Team analytics

Enable **Team → Share request metrics with team** on Mac or add `--share-analytics` during Linux enrollment. Only the sending device reports a request, including all its routing attempts. Sharing metrics is independent of sharing compute.

[Open the team dashboard](https://relaypool.jxh.io/dashboard) with your enrollment account. Filter by device, model, pool, resource, or status. Search by request ID to inspect an individual route. The latest page refreshes about every 30 seconds.

Team logs retain 30 days of metadata, including history from offline devices. They exclude prompts, replies, keys, and provider error bodies. Summaries cover the newest 10,000 matches. Older matches remain available in the paginated log. The [Mac analytics view](../mac/README.md#analyze-inference-traffic) also supports local reports and JSON export.
