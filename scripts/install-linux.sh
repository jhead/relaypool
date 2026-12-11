#!/bin/sh
# Run from an extracted Linux release, or from this repository with Go installed.
set -eu
umask 077
if [ "$(uname -s)" != Linux ]; then
    echo "Run this installer on Linux or inside WSL2." >&2
    exit 1
fi
if [ "$#" -eq 0 ]; then
    echo "Usage: $0 --control https://YOUR-WORKER --name office [--llama-url http://127.0.0.1:8080/v1 [--model ID ... | --all-models] --advertise https://office.YOUR-TAILNET.ts.net --listen 127.0.0.1:11459]" >&2
    exit 2
fi
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if ! systemctl --user show-environment >/dev/null 2>&1; then
    echo "A running systemd user manager is required for the background service. For a foreground session, use relaypool enroll with the same flags and --serve." >&2
    exit 1
fi
if systemctl --user is-active --quiet relaypool.service; then
    echo "RelayPool is already running. Use relaypool status to inspect it." >&2
    exit 1
fi
bindir="$HOME/.local/bin"
unitdir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
mkdir -p "$bindir" "$unitdir"
stage=$(mktemp -d "$bindir/.relaypool-install.XXXXXX")
trap 'rm -rf "$stage"' EXIT
if [ -f "$here/relaypool" ]; then
    install -m 0755 "$here/relaypool" "$stage/relaypool"
else
    (cd "$here/../agent" && go build -trimpath -o "$stage/relaypool" .)
fi
mv -f "$stage/relaypool" "$bindir/relaypool"
"$bindir/relaypool" enroll "$@"
install -m 0644 "$here/relaypool.service" "$unitdir/relaypool.service"
systemctl --user daemon-reload
systemctl --user enable --now relaypool.service
systemctl --user --no-pager status relaypool.service
