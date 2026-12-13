<h1 align="center">
  <img src="docs/relaypool.png" width="84" alt=""><br>
  RelayPool
</h1>

<p align="center">
  <strong>One OpenAI-compatible endpoint for your Mac, Linux GPUs, and OpenRouter.</strong>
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

If your desktop GPU is busy, RelayPool can send the next request to your Mac. Your client keeps the same URL. Each request runs on a single backend.

- **Balance concurrent requests.** Set limits per server and route new work to the least busy machine.
- **Choose your fallback.** Try your own machines first, then OpenRouter with rate and spending limits.
- **Share a GPU with your team.** Pick models from llama.cpp’s catalog and share them over Tailscale.
- **Trace each request.** See routing attempts, time to first token, and reported costs. Team logs are opt-in and exclude prompts and replies.

## Quick start

You’ll need a running [llama.cpp server](docs/linux.md#start-a-model-server), an [OpenRouter key](mac/README.md#openrouter-credentials), or a team that already shares a model.

### macOS

1. [Download the DMG](https://github.com/jhead/relaypool/releases/latest/download/RelayPool-macOS-arm64.dmg) for Apple Silicon running macOS 14 or later. Drag **RelayPool** to **Applications** and open it.
2. Open **This device → Add resource**. Enter your llama.cpp URL (e.g. `http://127.0.0.1:8080/v1`) or choose **OpenRouter**. Select your models and save.

To use shared models instead, open **Team**, enter `https://relaypool.jxh.io`, and choose **Start device enrollment**.

### Linux and WSL

Install the signed package on Ubuntu 22.04+ or Debian 12+ with systemd.

```sh
curl -fsSLo relaypool.sources https://relaypool.jxh.io/apt/relaypool.sources &&
  sudo install -m 0644 relaypool.sources /etc/apt/sources.list.d/ &&
  sudo apt update && sudo apt install relaypool
```

Enroll as your regular user and approve the code in a browser. This example connects a local llama.cpp server. For team models only, omit `--llama-url` and `--all-models`. To [share your GPU](docs/linux.md#share-a-gpu-over-tailscale), use the Tailscale setup instead.

```sh
relaypool enroll --control https://relaypool.jxh.io \
  --llama-url http://127.0.0.1:8080/v1 --all-models
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
```

### Send a request

Set your client's base URL to **`http://127.0.0.1:11458/v1`** and the model to **`auto`**. If your client requires a key, use `local` with the default settings.

```sh
curl http://127.0.0.1:11458/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"auto","messages":[{"role":"user","content":"Say hello in five words."}]}'
```

Use an exact model ID from `GET /v1/models` to route only to machines serving that model.

## Guides

[Mac app](mac/README.md) · [Linux and WSL](docs/linux.md) · [Teams and privacy](docs/teams.md) · [Routing and limits](agent/README.md#routing-and-health) · [Self-hosting](cloud/README.md) · [Build and test](RELEASES.md#build-and-test)
