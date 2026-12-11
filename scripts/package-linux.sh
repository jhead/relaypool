#!/bin/sh
set -eu
if [ "$#" != 1 ]; then echo "Usage: $0 OUTPUT_DIRECTORY" >&2; exit 2; fi
mkdir -p "$1"
dest=$(CDPATH= cd -- "$1" && pwd)
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
for arch in amd64 arm64; do
    name="RelayPool-linux-$arch"
    mkdir "$stage/$name"
    (cd "$here/../agent" && GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -o "$stage/$name/relaypool" .)
    cp "$here/install-linux.sh" "$here/relaypool.service" "$stage/$name/"
    cp "$here/../agent/README.md" "$stage/$name/README.md"
    COPYFILE_DISABLE=1 tar -czf "$dest/$name.tar.gz" -C "$stage" "$name"
done
