# RelayPool agent

The agent runs on macOS, Linux and WSL. Clients address a pool name or exact upstream model ID at `http://127.0.0.1:11458/v1`. The agent selects a backend for each complete chat request. Simultaneous requests can run on different devices. A single generation runs on one backend.

## Local quick start

Build with Go 1.23 or newer, then start the agent.

```sh
go build -o relaypool .
./relaypool serve
```

Start a local OpenAI-compatible server. `relaypool discover` lists reachable local servers and their exact model IDs. Configure the resource in the Mac app or submit the following file as a replacement configuration. Choose a unique resource ID before sharing it with your team.

```json
{
  "device_name": "My MacBook",
  "control_url": "",
  "contribute": false,
  "peer_listen": "127.0.0.1:11459",
  "advertise_url": "",
  "resources": [{
    "id": "my-mac-server",
    "name": "M4 Max",
    "kind": "openai",
    "base_url": "http://127.0.0.1:8080/v1",
    "model": "replace-with-upstream-id",
    "models": ["replace-with-upstream-id"],
    "api_key_env": "",
    "max_concurrent": 1,
    "rpm": 0,
    "monthly_usd": 0
  }],
  "pools": [{"name": "private", "strategy": "ordered", "members": ["my-mac-server"]}]
}
```

```sh
./relaypool config apply config.json

curl --fail-with-body http://127.0.0.1:11458/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"private","messages":[{"role":"user","content":"What hardware are you running on?"}]}'
```

Use `"stream":true` and `curl -N` for SSE. An OpenAI-compatible SDK can use the same base URL and pool name. A dummy SDK API key works with the default loopback setup. Set `RELAYPOOL_API_KEY` on the agent and configure that value in clients to require a local inference bearer. On shared operating-system accounts and multi-user machines, configure this before enabling paid resources.

## Discover backend models

Run `relaypool discover` for local servers or `relaypool discover --all` for every preset, including ones that did not answer. The Mac catalog uses authenticated `GET /admin/discover`. The agent checks loopback on ports 11434, 1234, 8080 and any configured loopback URLs concurrently for up to two seconds, without proxying, following redirects or sending credentials. Preset names describe conventional ports. Detection verifies a model catalog, not the server brand. No LAN scan, engine installation, or model downloads occur.

Use `kind: "openai"` for an OpenAI-compatible Chat Completions API. A bare origin gets `/v1`. A custom API prefix like `https://gateway.example/team/openai` stays intact. RelayPool appends `/models` and `/chat/completions`. Hosted endpoints require HTTPS. HTTP is allowed on loopback and Tailscale. Authentication is optional Bearer via `api_key_env`. The supported interface is chat, including streaming. The upstream interface excludes embeddings and provider-specific authentication. Local clients can also use the stateless Responses and Messages adapters described below.

When **GET /models returns 404 or 405**, generic resources use the manually configured IDs without verifying availability. Authentication failures, malformed catalogs and timeouts still make the backend unavailable. Existing `llama` entries retain strict catalog checks. Compatible resources use the legacy `llama` relay type when advertised so older team devices retain private routing. OpenRouter requires its own type and [credit checks](#openrouter-limits).

[Linux CLI and configuration examples](../docs/linux.md#manage-the-running-router)


Run `relaypool models --url http://127.0.0.1:8080` to list the chat model IDs advertised by a server. The command works before enrollment and while the daemon is running. Provide the origin, API base URL, or full models URL. For protected servers, use `--api-key-env NAME`. The Mac editor calls the authenticated local `POST /admin/models` endpoint for the same list. Save up to 256 distinct, ordered model IDs on one resource. The first selected ID is its configured default. All selected models share its resource ID, concurrency, rate allowance and budget. The router probes one catalog per resource and publishes the available subset in selection order. A missing default temporarily promotes the next available selected model. Clients can discover exact IDs and pool aliases at the router’s own `/v1/models` endpoint.

## Enroll a contributor

From a stopped agent, this command creates a resource and enrolls the WSL device under the account you choose in the browser. Replace the control origin, model ID and tailnet addresses. Bind the peer listener to a reachable Tailscale interface inside WSL or arrange forwarding from Windows. The locally running llama.cpp server can stay on loopback.

```sh
./relaypool enroll --control https://relay.example.com --name "RTX desktop" \
  --url http://127.0.0.1:8080/v1 --max-concurrent 1 \
  --advertise http://desktop.your-tailnet.ts.net:11459 --listen 100.64.0.12:11459 --serve
```

Open the printed URL on any device, enter the short code, sign in and approve the named device. The Mac app can also start enrollment on a running daemon. A router-only device can omit the resource and advertisement flags. Each machine keeps its own device credential. To manage an installed Linux service, see the [Linux service guide](../docs/linux.md#run-the-service).

On first enrollment, the CLI selects a sole advertised chat model automatically. With several models, pass repeated options such as `--model qwen-small --model qwen-large` or choose `--all-models` to save the current catalog. Future catalog additions require another selection. Explicit IDs support setup while the backend is offline. Rerunning enrollment for the same URL preserves the existing resource ID and its pool references. With no selection flags, it keeps the previous selection. A still-valid device credential is reused. Supply `--api-key-env NAME` during enrollment and set the same variable in the running service environment for a protected backend.

The advertised origin must be reachable by teammates. Use HTTP on Tailscale IPs or full `.ts.net` names. For public endpoints use HTTPS with a reverse proxy forwarding exclusively to the peer listener. A loopback advertisement works with a loopback development control plane. Never publish the local admin/inference listener. Prompts and completions travel directly between the router and contributor. The serving contributor can read any prompts you route to it.

## Routing and health

Model routing ignores differences in ASCII capitalization across backends. Each backend receives its advertised spelling. If one backend offers multiple case variants, use an exact spelling to select one there. Provider prefixes, punctuation, and quantization suffixes remain significant.

- `GET /v1/models` lists `auto`, configured pool aliases and distinct exact model IDs available across the resources. Request `"model":"private"` to use each pool member’s first available selected model, or `"model":"qwen/large"` to use only resources serving that exact ID. Request `"model":"pool:private:qwen/large"` to restrict both the pool and the model. An exact-model request never silently falls back to a different model.
- Pool aliases take precedence over an upstream ID with the same name. The `pool:<pool-name>:<exact ID>` form preserves all characters in the exact ID, including embedded colons. For an actual upstream model named `auto`, use `pool:auto:auto`. Discovery returns the qualified spelling for conflicting or reserved-prefix names.
- Older single-model resource configurations load as one selected model. For new configurations, use `models` for the ordered selection and `model` for its first ID. Pools refer to stable resource IDs and remain local to each router.
- `auto` chooses compatible endpoints (including hosted APIs) before the dedicated OpenAI and OpenRouter resources. It ranks them by the fraction of occupied slots, with local compute preferred on ties. A custom `ordered` pool tries members in the configured order. `least_busy` sends concurrent work to the configured member with the lowest fraction of occupied slots and breaks ties by member order. Pick explicit members for model compatibility, privacy and quality requirements.
- Each contributor enforces `max_concurrent` atomically across local clients and all peers. Set it to 1 for a desktop that saturates on one generation, or to the concurrency your upstream server supports. Valid explicit values are 1–1,024. An omitted or zero value selects 1 for compatible servers and 4 for OpenAI and OpenRouter. Model entries for the same backend URL, or entries sharing one key for OpenAI or OpenRouter, use the strictest configured limit for that backend.
- A slot stays occupied through the response body, including streamed tokens. A saturated backend is skipped even in an ordered pool. Local clients receive HTTP 429 and `Retry-After: 1` when all available slots are busy. The contributor releases the slot when the upstream HTTP request ends or the client disconnects. Register each backend with one contributing agent. Other daemons and traffic that bypasses RelayPool are outside its slot count.
- Capacity and in-flight counts are included in contribution heartbeats. While load changes, the agent coalesces updates on a two-second timer. The router prefers other members when a snapshot reports saturation. If every remote candidate appears occupied, it can ask a contributor directly in case a slot just freed.
- Resources are probed via `GET <base>/models` every 15 seconds. Each selected ID is matched against the same catalog response. Contribution heartbeats report configured resources and the subset currently serving requests. A sleeping host's heartbeat expires after 90 seconds. A connection refusal can trigger failover sooner. The local inventory also reports health failures and their cause.
- Pre-stream retry covers connection establishment failures, HTTP 429/502/503/504 and OpenRouter 402/403. After response headers reach the client, a broken stream ends that request. Ambiguous transport losses do not replay a potentially billable prompt. Cancelling the local request cancels the upstream HTTP request.
- Pause rejects new inference and marks the device’s shared resources offline on the next heartbeat. Active requests may finish. The workload view keeps active calls and the latest 32 outcomes in memory. It stores pool and resource IDs, start time and outcome, without prompt or completion content.
- Set `"reasoning_effort":"low"` for chat or `"reasoning_effort":"high"` for jobs in the Chat Completions request. Omit the field to use the backend default. Shared requests accept `none`, `minimal`, `low`, `medium`, `high`, `xhigh` and `max`. RelayPool forwards the field unchanged to compatible servers and maps it to `reasoning.effort` on eligible OpenRouter endpoints. The backend determines which levels it supports and how they affect generation. Both routers on a shared route need v0.2.11 or newer.
- Shared endpoints and metered providers accept text chat, client-defined function tools, tool choices, and assistant/tool history. The caller executes functions and returns their results. OpenRouter chooses the provider and determines whether the model supports the requested features. Shared requests support streaming, sampling, stop sequences and output length. Shared OpenAI and OpenRouter routes also accept image input. Other shared routes keep their text-only media policy. Shared routes reject provider-hosted tools, custom provider options and arbitrary backend extensions. Direct routing to compatible servers forwards additional options supported by that server. The Messages adapter and Responses requests to other backend types use this same Chat Completions interface.
- The router refreshes resource inventory and signed access grants in the background. Each serving relay verifies the grant locally. A valid grant can authorize new requests during a control-plane outage until its expiry (at most five minutes). A new process needs a fresh snapshot. Mixed-version installations with older agents or Workers use online validation.

To verify a specific route, run `relaypool check RESOURCE_ID` using an ID from `relaypool status`. In scripts a failed connection check exits nonzero. `relaypool private-only on` limits inference to local loopback and verified tailnet endpoints. `relaypool private-only off` restores ordinary routing. Each command targets your running daemon. [Tailscale setup and runtime behavior](../docs/teams.md#tailscale-and-private-inference)

## OpenAI API

Create an [OpenAI API key](https://platform.openai.com/api-keys) and make it available to the router as `OPENAI_API_KEY`. See [Linux service setup](../docs/linux.md#manage-the-running-router) or [Mac Keychain setup](../mac/README.md#openai-api).

```sh
relaypool models --openai
relaypool resource set --openai --model gpt-5-mini --max-concurrent 4 --rpm 20
```

Choose a chat or reasoning model from your [model list](https://developers.openai.com/api/reference/resources/models/methods/list). The catalog includes other model types too. Repeat `--model` to expose more models. An equivalent entry in `resources` looks like this.

```json
{
  "id": "openai-project",
  "name": "OpenAI",
  "kind": "openai_api",
  "base_url": "https://api.openai.com/v1",
  "api_key_env": "OPENAI_API_KEY",
  "model": "gpt-5-mini",
  "models": ["gpt-5-mini"],
  "max_concurrent": 4,
  "rpm": 20
}
```

- Select `pool:auto:gpt-5-mini` for that model or use a dedicated pool to pin requests to this project. The `openai_api` type fixes the destination to OpenAI. The existing `openai` type remains a generic compatible endpoint.
- On the key host, `POST /v1/responses` forwards [native Responses](https://developers.openai.com/api/reference/resources/responses/methods/create), including streaming and hosted tools. OpenAI receives the original options with the selected model ID. Use `"store":false` to request a stateless response. RelayPool does not expose follow-up retrieval endpoints for background jobs.
- With v0.2.18 or newer on both devices, team requests to `/v1/responses` stay on the Responses API. The requesting router sends the original input to the authenticated relay. The host uses its own key and enforces the selected model and limits. Chat Completions clients continue to use [Chat Completions](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create).
- Shared Responses runs statelessly with `store: false`. Send complete history with each turn. When a [reasoning model calls a function](https://developers.openai.com/api/docs/guides/reasoning), append all returned output items in order, including encrypted reasoning, followed by the function result with its matching `call_id`. RelayPool preserves these items and forwards native stream events. Shared requests support client functions, custom tools and inline or URL images. Stored conversations, project files, hosted tools and background jobs remain unavailable to peers.
- Team and local traffic consume the same credits and share concurrency and rate limits. Zero RPM disables the local rate limit. RelayPool records reported tokens and leaves unavailable cost data blank. Review [OpenAI usage](https://platform.openai.com/usage) for actual charges. RelayPool applies no dollar cap to OpenAI.

## OpenRouter image input

Send [image URLs or inline base64 images](https://openrouter.ai/blog/tutorials/send-image-to-llm/) in Chat Completions messages. Use a pool or model that routes to OpenRouter. On a team, update both the requesting router and the resource host to v0.2.15 or later. RelayPool forwards the references without downloading them. OpenRouter decides whether the selected model accepts the input. The JSON request limit is 32 MiB, including base64 encoding.

```json
{
  "model": "pool:auto:deepseek/deepseek-v4.1-flash-1017",
  "messages": [{
    "role": "user",
    "content": [
      {"type": "text", "text": "Describe this image."},
      {"type": "image_url", "image_url": {"url": "https://example.org/photo.png", "detail": "auto"}}
    ]
  }]
}
```

## OpenRouter limits

Create a dedicated OpenRouter key for a single contributing agent. Set a monthly or lifetime credit limit and avoid extra paid processing in workspace defaults. Store the key as an environment variable accessible to the daemon. The Mac app can manage a referenced key in Keychain. An example resource is shown below.

```json
{
  "id": "my-openrouter",
  "name": "OpenRouter fallback",
  "kind": "openrouter",
  "base_url": "https://openrouter.ai/api/v1",
  "model": "qwen/qwen3-32b",
  "models": ["qwen/qwen3-32b"],
  "api_key_env": "OPENROUTER_API_KEY",
  "max_concurrent": 4,
  "rpm": 6,
  "monthly_usd": 5
}
```

**Set the spending limit on the key in OpenRouter.** Before each request, the host checks [the key’s current cap and remaining allowance](https://openrouter.ai/docs/api_reference/limits). RelayPool requires a positive monthly or lifetime cap at or below `monthly_usd` and a positive remaining balance. If verification fails, the host skips the resource. The existing `monthly_usd` setting and `--monthly-usd` flag set the largest key limit RelayPool will accept.

OpenRouter enforces spending, including for concurrent requests. RelayPool enforces the configured concurrency and rolling 60-second request limits across local and team callers. Resources using the same key on one host share those slots and rate history. For v0.2.16 and later, the agent leaves any old `spend.json` file untouched and ignores it. There is no independent local dollar budget.

RelayPool forwards the selected model and any requested output limit. If the client leaves the limit out, OpenRouter uses its default. [Provider choice and failover](https://openrouter.ai/docs/guides/routing/provider-selection) follow OpenRouter’s settings. Background model discovery still checks which configured models are available.

On the host, `relaypool status` shows the last verified `key_used_usd` and `key_limit_usd`. Analytics records [reported request costs](https://openrouter.ai/docs/cookbook/administration/usage-accounting) when available. In-flight usage can take time to appear.

## Request analytics

The local analytics endpoint and the Mac app track requests, routing attempts, timing, model/resource identifiers and reported token usage. Prompts and generated text are excluded. Team analytics uploads are **opt-in per device** through `share_analytics` in the agent configuration. Turning it on allows team members to see the model and resource names used for requests originating on that device. Contributor execution is recorded locally; the routing device owns the shared request event.

A late client disconnect after a successful response copy or a flushed stream completion counts as success. RelayPool recognizes `[DONE]` and single-choice finish events, including tool calls. A client disconnect during generation can still show HTTP 200 because the provider already sent the response headers. The request outcome and routing attempt capture how the stream ended. Usage alone does not establish completion.

Use `GET /admin/analytics?scope=local&hours=24&role=client` with the local admin Bearer token. Set `role=contributor` to inspect peer work, or use `scope=team` to view participating clients on the current team. The optional `pool`, `model`, and `resource` filters match display names. The daemon sends eligible events in retryable, deduplicated batches every ten seconds. Reports can lag while a device is offline.

Latency is measured across routing attempts and response delivery. Time to first token is measured on streaming responses that contain a generated delta. Output throughput combines reported output tokens after the first one and time elapsed after that first delta. Sample counts identify which backends returned usage, cost, or timing data. The local streaming sampler bounds each event line to 128 KiB and non-streaming JSON observation to 1 MiB. Larger responses still pass through, with metrics unavailable when the sampler cannot read the relevant fields. Local retention is 30 days or 50,000 completed requests. Each report covers up to 10,000 matching records and lists the 60 most recent traces, with up to 32 routing attempts per trace. D1 team events expire after 30 days.

## Client setup

Use `relaypool harness list` to inspect user-level configuration paths. Each entry has a copyable snippet and launch command. Select `codex`, `claude`, `opencode` or `hermes`. [Client setup, profile paths and limitations](../docs/clients.md)

```sh
relaypool harness show codex --model auto
relaypool harness add codex --model auto
codex --profile relaypool
relaypool harness remove codex
```

The loopback server accepts `POST /v1/responses` and `POST /v1/messages`. [OpenAI API resources](#openai-api) receive Responses directly, including across team relays. For other resources, RelayPool translates Responses to Chat Completions. Messages always uses the translator. Both adapters support JSON and streaming replies for stateless text, images and client functions. They reassemble tool arguments before delivery and need complete conversation history each turn.

## Administration

[Pause controls](../docs/linux.md#pause-inference) use authenticated `POST /admin/pause`. Send `{"paused":true}` for all routing, `{"scope":"sharing","paused":true}` for incoming team requests, or `{"scope":"resource","resource_id":"desktop","paused":true}` for one resource. Use `false` to resume each independently. A paused host rejects new peer requests immediately, including requests with unexpired grants.

```sh
./relaypool status
./relaypool config
./relaypool resource pause RESOURCE_ID_OR_NAME
./relaypool resource resume RESOURCE_ID_OR_NAME
./relaypool sharing pause
./relaypool sharing resume
./relaypool pause
./relaypool resume
./relaypool invite
./relaypool join INVITE_CODE
./relaypool devices
./relaypool revoke DEVICE_ID
```

A team invite moves the joining user's account and its devices to the inviter's team. The device list and revocation commands operate on your own account. Revocation prevents grant renewal. Previously issued inference grants can last up to five minutes.

The app and CLI use a local bearer in `~/.relaypool/admin.token`. `GET /admin/status` returns resource health, workload history, account team and global counts. `GET /admin/config` and `PUT /admin/config` read and replace the full config. Backend credentials are references to environment variables. A changed peer bind address takes effect on save, and an unavailable port causes the save to fail.

Set `RELAYPOOL_HOME` to relocate the private state directory or `RELAYPOOL_LISTEN` to change the loopback host and port. Config, device identity, bearer and RPM history are owner-readable files. Keep the directory on a local filesystem that supports advisory locks and atomic rename. The admin API rejects browser-origin requests and non-loopback hostnames.

Run `go test -race ./...` for routing, streaming, authentication, distribution and accounting tests.
