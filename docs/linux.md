# RelayPool on Linux and WSL

[Install with APT](../README.md#linux-and-wsl) on Ubuntu 22.04+ or Debian 12+ (amd64 or arm64). The package includes the CLI and a systemd user service. On WSL, [enable systemd](https://learn.microsoft.com/en-us/windows/wsl/systemd) and keep the distro running while teammates use the GPU.

## Start a model server

RelayPool connects to an existing model server. If you already have one, check the URL with `relaypool models --url http://127.0.0.1:8080`.

For a new server, install [llama.cpp](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md) with Metal on Mac or CUDA on an NVIDIA desktop. Run the following with a GGUF model that fits your machine.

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
    --name "RTX desktop" --llama-url http://127.0.0.1:8080/v1 \
    --all-models --max-concurrent 1 \
    --listen "$ip:11459" --advertise "http://$ip:11459"
```

Approve the device code in a browser using the same account you use on your Mac. [Start the service](#run-the-service), then run `relaypool check "RTX desktop"` on another enrolled machine or choose **Check connection** on your Mac.

- Replace `--all-models` with repeated `--model ID` flags to share only specific models.
- Match `--max-concurrent` to the number of simultaneous requests llama.cpp can serve. All models on one server share its slots.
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

The installer verifies the archive, selects all models at `http://127.0.0.1:8080/v1`, and shares one slot. It detects where Tailscale runs and prints any required Windows forwarding command. It starts a systemd user service when available or runs in the foreground. Use `--llama-url URL` or `--max-concurrent N` to change the defaults. Omit `--rtx` to install only the CLI in `~/.local/bin`.

## Run the service

```sh
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
relaypool status
```

Use `systemctl --user status relaypool` to check the service and `journalctl --user -u relaypool -f` to follow its logs. To keep the user service running after logout, use `sudo loginctl enable-linger "$USER"`. Windows must still start the WSL distro. Without a user service manager, run `relaypool serve` in a terminal.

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
