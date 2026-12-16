<h1 align="center">
  <img src="docs/relaypool.png" width="84" alt=""><br>
  RelayPool
</h1>

<p align="center">
  <strong>One inference endpoint for all your GPUs.</strong>
</p>

<p align="center">
  <a href="https://github.com/jhead/relaypool/releases/latest/download/RelayPool-macOS-arm64.dmg">Download for Mac</a> ·
  <a href="#linux-and-wsl">Linux &amp; WSL</a> ·
  <a href="https://relaypool.jxh.io/dashboard">Dashboard</a>
</p>

<p align="center">
  <img src="mac/preview.png" width="760" alt="RelayPool on macOS showing a busy workstation, an available MacBook Pro, OpenRouter, and two recent workloads">
</p>

## Why RelayPool?

Combine desktop GPUs, Apple silicon Macs, and hosted models behind one OpenAI-compatible endpoint.

- **Balance requests** across machines as their slots fill up.
- **Discover local models** in Ollama, LM Studio, and llama.cpp.
- **Choose your fallback** with ordered pools, [OpenAI](agent/README.md#openai-api), or OpenRouter.
- **Share compute** over Tailscale while provider keys stay on their host.
- **Trace requests** with per-model latency, usage, and opt-in team reports.

## Quick start

Start a local model server, connect a hosted API, or join a team that already shares models.

### macOS

1. [Download the DMG](https://github.com/jhead/relaypool/releases/latest/download/RelayPool-macOS-arm64.dmg) for Apple Silicon running macOS 14 or later. Drag **RelayPool** to **Applications** and open it.
2. Open **This device → Add resource**. Choose a detected server, **OpenAI**, **OpenRouter**, or **OpenAI-compatible endpoint**. Select your models and save.

To use shared models instead, open **Team**, enter `https://relaypool.jxh.io`, and choose **Start device enrollment**.

### Linux and WSL

Install the signed package on Ubuntu 22.04+ or Debian 12+ with systemd.

```sh
curl -fsSLo relaypool.sources https://relaypool.jxh.io/apt/relaypool.sources &&
  sudo install -m 0644 relaypool.sources /etc/apt/sources.list.d/ &&
  sudo apt update && sudo apt install relaypool
```

Run as your regular user. The example connects one detected server and selects its current models. If several are running, replace `--detect` with `--engine ollama`, `--engine lmstudio`, `--engine llama.cpp`, or `--url URL`. For team access alone, omit `--detect --all-models`. Approve the code in your browser.

```sh
relaypool discover
relaypool enroll --control https://relaypool.jxh.io --detect --all-models
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
```

[Manage resources and pools](docs/linux.md#manage-the-running-router) · [Share a GPU over Tailscale](docs/linux.md#share-a-gpu-over-tailscale)

### Send a request

Using Codex, Claude Code, OpenCode or Hermes? [Connect your client](docs/clients.md) from **Overview** or the CLI.

In your OpenAI-compatible client, set the base URL to **`http://127.0.0.1:11458/v1`** and the model to **`auto`**. If your client requires a key, use `local` with the default settings.

```sh
curl http://127.0.0.1:11458/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"auto","messages":[{"role":"user","content":"Say hello in five words."}]}'
```

Use an exact model ID from `GET /v1/models` to route only to machines serving that model.

## Guides

[Mac app](mac/README.md) · [Linux and WSL](docs/linux.md) · [Teams and privacy](docs/teams.md) · [Routing and limits](agent/README.md#routing-and-health) · [Self-host on Cloudflare](docs/self-hosting.md) · [Build and test](RELEASES.md#build-and-test)
