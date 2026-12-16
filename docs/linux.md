# RelayPool on Linux and WSL

[Install with APT](../README.md#linux-and-wsl) on Ubuntu 22.04+ or Debian 12+ (amd64 or arm64). The package includes the CLI and a systemd user service. On WSL, [enable systemd](https://learn.microsoft.com/en-us/windows/wsl/systemd) and keep the distro running while teammates use the GPU.

## Start a model server

RelayPool connects to a running model server. Run `relaypool discover` before enrollment or while the service runs. `relaypool discover --all` also shows inactive presets and configured local URLs. Detection checks loopback only and sends no API keys.

| Server | CLI preset | Default API base |
| --- | --- | --- |
| [Ollama](https://docs.ollama.com/api/openai-compatibility) | `--engine ollama` | `http://127.0.0.1:11434/v1` |
| [LM Studio](https://lmstudio.ai/docs/developer/openai-compat) | `--engine lmstudio` | `http://127.0.0.1:1234/v1` |
| [llama.cpp](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md) | `--engine llama.cpp` | `http://127.0.0.1:8080/v1` |

Use `--detect` for a single server advertising models. For a custom port, Tailscale host, or hosted API, specify `--url`. A bare origin gets `/v1`. Other API base paths are preserved. `--llama-url` remains an alias for `--url`.

For example, install llama.cpp with Metal on Mac or CUDA on an NVIDIA desktop. Run the following with a GGUF model that fits your machine.

```sh
llama-server -m /path/to/model.gguf --alias desktop-chat \
  --host 127.0.0.1 --port 8080 --parallel 1 -ngl 99
```

Keep this process running. RelayPool lists the model as `desktop-chat`. For local use on a Mac, continue with [Add resource](../mac/README.md#connect-resources).

## Share a GPU over Tailscale

Register the server once, on the machine that runs it. For example, run RelayPool alongside llama.cpp inside WSL. The desktop stays available when your laptop sleeps. Advertising the same GPU from two routers can double its apparent capacity.

### Tailscale runs inside Linux

After installing the APT package, use this enrollment command in place of the one in the quick start. If RelayPool is already running, stop it first with `systemctl --user stop relaypool` once requests finish.

```sh
ip=$(tailscale ip -4) &&
  relaypool enroll --control https://relaypool.jxh.io \
    --name "RTX desktop" --engine llama.cpp \
    --all-models --max-concurrent 1 \
    --listen "$ip:11459" --advertise "http://$ip:11459"
```

Approve the device code in a browser using the same account you use on your Mac. [Start the service](#run-the-service), then run `relaypool check "RTX desktop"` on another enrolled machine or choose **Check connection** on your Mac.

- Replace `--all-models` with repeated `--model ID` flags to share only specific models.
- Match `--max-concurrent` to the number of simultaneous requests the server can serve. All models on one server share its slots.
- Add `--share-analytics` to include requests originating on this machine in team reports.

### Tailscale runs on Windows

With the APT package installed in WSL, run this in Windows PowerShell. It requires a free port 8443 and Windows localhost forwarding to WSL.

```powershell
tailscale serve --bg --https=8443 http://127.0.0.1:11459
```

In the Linux enrollment command above, omit the `ip=` line, set `--listen 127.0.0.1:11459`, and use the HTTPS origin printed by Tailscale Serve for `--advertise`. Only forward the peer listener on 11459. Keep the client and admin port 11458 on loopback. See [private inference](teams.md#tailscale-and-private-inference) for the WSL networking tradeoff.

### One-command alternative for a fresh installation

If you prefer a per-user install without APT, start llama.cpp and connect Tailscale, then run the installer inside Linux or WSL.

```sh
curl -fsSL https://relaypool.jxh.io/install.sh | sh -s -- --rtx
```

The installer verifies the archive, selects all models at `http://127.0.0.1:8080/v1`, and shares one slot. It detects where Tailscale runs and prints any required Windows forwarding command. It starts a systemd user service when available or runs in the foreground. Use `--url URL` or `--max-concurrent N` to change the defaults. Omit `--rtx` to install only the CLI in `~/.local/bin`.

## Run the service

```sh
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
relaypool status
```

Use `systemctl --user status relaypool` to check the service and `journalctl --user -u relaypool -f` to follow its logs. To keep the user service running after logout, use `sudo loginctl enable-linger "$USER"`. Windows must still start the WSL distro. Without a user service manager, run `relaypool serve` in a terminal.

## Connect a coding client

Use `relaypool harness list` to inspect available configurations. [Set up Codex, Claude Code, OpenCode or Hermes](clients.md) in the environment where you run that client. WSL and Windows have separate home directories.

## Manage the running router

The following commands use the authenticated local service. For local-only use, [start the service](#run-the-service) without enrolling. Choose one or more examples, replacing model names with the IDs your server returns.

```sh
relaypool resource set --detect --all-models
relaypool resource set --engine ollama --resource-name Desktop \
  --model qwen3:8b --model gemma3:4b --max-concurrent 2
relaypool models --url https://api.example.com/inference --api-key-env HOSTED_KEY
relaypool resource set --url https://api.example.com/inference \
  --resource-name Hosted --model vendor/chat --api-key-env HOSTED_KEY --rpm 20
relaypool models --openai
relaypool resource set --openai --model gpt-5-mini --rpm 20 --max-concurrent 4
relaypool resource set --openrouter --api-key-env ROUTER_KEY \
  --model vendor/model --rpm 10 --monthly-usd 5 --max-concurrent 4
```

`resource set` updates the same URL in place, preserving its ID, pool memberships and omitted settings. The first `--model` becomes the default. `--all-models` saves the current catalog, up to 256 IDs. With no selection, new servers must advertise exactly one model. Use explicit IDs for offline setup or [servers without a catalog](../agent/README.md#discover-backend-models). The same flags work with `enroll` on a stopped service.

**Provider credentials.** Put `OPENAI_API_KEY=…`, `HOSTED_KEY=…` or `ROUTER_KEY=…` on separate lines in `~/.relaypool/service.env`, set permissions with `chmod 600 ~/.relaypool/service.env`, and restart the user service when idle. Discovery commands that query a protected catalog also need the variable exported in the invoking shell. Only the variable name goes in config. Both OpenAI commands default to `OPENAI_API_KEY`. Use `--api-key-env NAME` to override it. Select [OpenAI chat or reasoning models](../agent/README.md#openai-api) from the catalog.

OpenRouter requires a [dedicated capped key](../agent/README.md#openrouter-limits). Set the spending limit in OpenRouter. The `--monthly-usd` option sets the highest monthly or lifetime key cap RelayPool will accept. For other hosted APIs, enforce budgets with the provider. They can receive `auto` traffic alongside your own machines.

**Pools and reports.** Use IDs from `relaypool status`. Pool member order matters with `ordered`. Use `least_busy` for load balancing. Remove a resource from its pools before deleting it.

```sh
relaypool status
relaypool pool set everyday least_busy FIRST_ID SECOND_ID
relaypool check FIRST_ID
relaypool analytics --hours 24 --pool everyday > report.json
relaypool analytics --role contributor --resource FIRST_ID
relaypool analytics --scope team --hours 168 --model vendor/chat
relaypool pool remove everyday
relaypool resource remove FIRST_ID
```

`relaypool pause` and `relaypool resume` control routing. Use `relaypool private-only on` to restrict inference to verified private routes. For teams, use `relaypool invite`, `relaypool join CODE`, `relaypool devices` and `relaypool revoke DEVICE_ID`.

### Pause inference

For gaming, run these commands on the GPU host. Use a name or an ID from `relaypool status`.

```sh
relaypool resource pause "RTX desktop"
relaypool resource resume "RTX desktop"
relaypool sharing pause
relaypool sharing resume
```

A local resource pause blocks new local and team work for that resource. Pausing a remote entry skips it on this router only. A sharing pause blocks incoming team requests while keeping your own routing available. `relaypool pause` blocks all new routing on this device. `relaypool resume` keeps the individual pauses. Running requests finish, and the model server stays up.

The equivalent top-level config fields are `"paused_resources": ["desktop"]` (IDs only) and `"sharing_paused": true`. The independent global pause persists in `paused.json`.

### Configure with JSON

Export the full configuration, edit the copy, then apply it without restarting. This replaces the entire configuration, including pools. Keep existing resource IDs. To configure a stopped service, edit `~/.relaypool/config.json` before starting it. `RELAYPOOL_HOME` overrides the directory.

```sh
relaypool config > router.json
${EDITOR:-vi} router.json
relaypool config apply router.json
```

A minimal local configuration follows. For a team, preserve `control_url`. Set `share_analytics` for opt-in request metadata. Set `contribute`, `peer_listen` and `advertise_url` together to share your configured resources over [Tailscale](#share-a-gpu-over-tailscale). Enroll separately to authorize the device.

```json
{
  "device_name": "Desktop",
  "private_only": false,
  "share_analytics": false,
  "contribute": false,
  "resources": [
    {
      "id": "desktop", "name": "Ollama", "kind": "openai",
      "base_url": "http://127.0.0.1:11434/v1",
      "models": ["qwen3:8b", "gemma3:4b"],
      "max_concurrent": 1, "rpm": 0
    }
  ],
  "pools": [{"name": "everyday", "strategy": "least_busy", "members": ["desktop"]}]
}
```

## Upgrade with APT

Restart when active requests have finished.

```sh
sudo apt update && sudo apt install --only-upgrade relaypool
systemctl --user restart relaypool
```

## Switch from the shell installer to APT

Install the APT package first. Skip enrollment to keep your existing configuration. Run the following as the account that installed the original service. It backs up the old unit and binary. Review any custom unit changes before migrating.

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
